package app

import (
	"fmt"
	"os"
	"strings"
	"time"

	"img-label-tui/internal/dataset"
	"img-label-tui/internal/imagecache"
	"img-label-tui/internal/kitty"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/fsnotify/fsnotify"
)

type File struct {
	Img     dataset.ImageFile
	Content string
}

type Model struct {
	root          string
	files         []File
	index         int
	textInput     textarea.Model
	width         int
	height        int
	watcher       *fsnotify.Watcher
	lastKeystroke time.Time
	lastSaved     string
	err           error
	ready         bool
	cache         imagecache.Cache
	navDir        int // -1 back, +1 forward
}

type fileWatchMsg fsnotify.Event

type saveMsg struct{}

type imageEncodedMsg struct {
	idx int
	img imagecache.Item
	err error
}

func Run(root string) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("create watcher: %w", err)
	}
	defer watcher.Close()

	if err := watcher.Add(root); err != nil {
		return fmt.Errorf("watch %s: %w", root, err)
	}

	ta := textarea.New()
	ta.Placeholder = "Enter labels here..."
	ta.Focus()
	ta.CharLimit = 0
	ta.SetHeight(3)
	ta.ShowLineNumbers = false

	m := Model{
		root:      root,
		files:     wrapFiles(dataset.ScanImages(root)),
		textInput: ta,
		watcher:   watcher,
		cache:     imagecache.New(),
	}

	if len(m.files) > 0 {
		m.loadFileContent(0)
	}

	p := tea.NewProgram(m, tea.WithAltScreen())

	go func() {
		for {
			select {
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				p.Send(fileWatchMsg(event))
			case _, ok := <-watcher.Errors:
				if !ok {
					return
				}
			}
		}
	}()

	_, err = p.Run()
	if err != nil {
		return fmt.Errorf("run program: %w", err)
	}
	return nil
}

func wrapFiles(imgs []dataset.ImageFile) []File {
	out := make([]File, 0, len(imgs))
	for _, img := range imgs {
		out = append(out, File{Img: img})
	}
	return out
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, m.ensureEncodedCmd(m.index), m.preloadCmds())
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.textInput.SetWidth(msg.Width)
		m.ready = true
		m.cache.Reset()
		cmd = tea.Batch(cmd, m.ensureEncodedCmd(m.index), m.preloadCmds())

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "esc":
			m.saveCurrent()
			return m, tea.Quit
		case "pgup", "ctrl+left":
			m.saveCurrent()
			if m.index > 0 {
				m.navDir = -1
				m.index--
				m.loadFileContent(m.index)
				cmd = tea.Batch(cmd, m.ensureEncodedCmd(m.index), m.preloadCmds())
			}
		case "pgdown", "ctrl+right":
			m.saveCurrent()
			if m.index < len(m.files)-1 {
				m.navDir = 1
				m.index++
				m.loadFileContent(m.index)
				cmd = tea.Batch(cmd, m.ensureEncodedCmd(m.index), m.preloadCmds())
			}
		default:
			var tiCmd tea.Cmd
			m.textInput, tiCmd = m.textInput.Update(msg)
			cmd = tea.Batch(cmd, tiCmd)

			m.lastKeystroke = time.Now()
			cmd = tea.Batch(cmd, tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return saveMsg{} }))
		}

	case saveMsg:
		if time.Since(m.lastKeystroke) >= 500*time.Millisecond {
			m.saveCurrent()
		}

	case fileWatchMsg:
		event := fsnotify.Event(msg)
		if event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
			currentPath := ""
			if m.index >= 0 && m.index < len(m.files) {
				currentPath = m.files[m.index].Img.Path
			}

			m.files = wrapFiles(dataset.ScanImages(m.root))

			if len(m.files) == 0 {
				m.index = 0
				m.textInput.SetValue("")
				m.lastSaved = ""
				m.cache.Reset()
				break
			}

			found := false
			for i, f := range m.files {
				if f.Img.Path == currentPath {
					m.index = i
					found = true
					break
				}
			}
			if !found {
				m.index = 0
				m.loadFileContent(0)
			}

			m.cache.Reset()
			cmd = tea.Batch(cmd, m.ensureEncodedCmd(m.index), m.preloadCmds())
		}

	case imageEncodedMsg:
		if msg.err != nil {
			m.err = fmt.Errorf("image encode: %v", msg.err)
			break
		}
		m.cache.Put(msg.idx, msg.img, m.index, m.navDir, len(m.files))
	}

	return m, cmd
}

func (m Model) View() string {
	if !m.ready {
		return "Initializing..."
	}
	if len(m.files) == 0 {
		return "No images in current directory."
	}

	_, topHeight := m.imageArea()

	statusLine := fmt.Sprintf(" %s %s [%d/%d]",
		lipgloss.NewStyle().Bold(true).Render("󰉏"),
		lipgloss.NewStyle().Bold(true).Render(m.files[m.index].Img.Display),
		m.index+1, len(m.files))

	if m.err != nil {
		statusLine += " " + lipgloss.NewStyle().Bold(true).Render(fmt.Sprintf("󰅚 %v", m.err))
	}

	fullWidth := lipgloss.NewStyle().Width(m.width)
	statusView := fullWidth.Render(statusLine)
	inputView := fullWidth.Render(m.textInput.View())
	helpView := fullWidth.Render(lipgloss.NewStyle().Faint(true).Render(" Ctrl+←/→: Nav | Ctrl+C: Quit"))
	footer := lipgloss.JoinVertical(lipgloss.Left, statusView, inputView, helpView)

	if topHeight == 0 {
		return footer
	}

	imgStr, startCol, startRow := m.viewImage(m.width, topHeight)

	blankLine := strings.Repeat(" ", max(0, m.width))
	var b strings.Builder
	for row := 1; row <= topHeight; row++ {
		if row == startRow {
			if startCol > 1 {
				b.WriteString(strings.Repeat(" ", min(startCol-1, m.width)))
			}
			b.WriteString(imgStr)
			if row < topHeight {
				b.WriteString("\n")
			}
			continue
		}
		b.WriteString(blankLine)
		if row < topHeight {
			b.WriteString("\n")
		}
	}

	return b.String() + "\n" + footer
}

func (m Model) imageArea() (w, h int) {
	statusHeight := 1
	helpHeight := 1
	inputHeight := m.textInput.Height()
	footerHeight := statusHeight + inputHeight + helpHeight
	th := m.height - footerHeight
	if th < 0 {
		th = 0
	}
	return m.width, th
}

func (m *Model) loadFileContent(idx int) {
	if idx < 0 || idx >= len(m.files) {
		return
	}

	content, err := dataset.LoadLabel(m.files[idx].Img)
	if err != nil {
		m.files[idx].Content = ""
		if !os.IsNotExist(err) {
			m.err = fmt.Errorf("read txt: %v", err)
		}
	} else {
		m.files[idx].Content = content
		m.err = nil
	}

	m.textInput.SetValue(m.files[idx].Content)
	m.lastSaved = m.files[idx].Content
	m.textInput.SetCursor(len(m.files[idx].Content))
}

func (m *Model) saveCurrent() {
	if m.index < 0 || m.index >= len(m.files) {
		return
	}
	content := m.textInput.Value()
	if content == m.lastSaved {
		return
	}

	m.files[m.index].Content = content
	if err := dataset.SaveLabel(m.files[m.index].Img, content); err != nil {
		m.err = fmt.Errorf("save failed: %v", err)
		return
	}
	m.err = nil
	m.lastSaved = content
}

func (m Model) ensureEncodedCmd(idx int) tea.Cmd {
	if idx < 0 || idx >= len(m.files) {
		return nil
	}
	if m.cache.Has(idx) {
		return nil
	}
	path := m.files[idx].Img.Path
	return func() tea.Msg {
		b64, w, h, err := kitty.EncodeFileAsPNGBase64(path)
		if err != nil {
			return imageEncodedMsg{idx: idx, err: err}
		}
		return imageEncodedMsg{idx: idx, img: imagecache.Item{PNGBase64: b64, Wpx: w, Hpx: h}}
	}
}

func (m Model) preloadCmds() tea.Cmd {
	idxs := imagecache.PrefetchIndices(m.index, m.navDir, len(m.files))
	var cmds []tea.Cmd
	for _, idx := range idxs {
		if c := m.ensureEncodedCmd(idx); c != nil {
			cmds = append(cmds, c)
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (m Model) viewImage(areaCols, areaRows int) (img string, startCol int, startRow int) {
	if len(m.files) == 0 {
		return "", 1, 1
	}
	it, ok := m.cache.Get(m.index)
	if !ok || it.PNGBase64 == "" {
		return "", 1, 1
	}
	return kitty.RenderCentered(it.PNGBase64, it.Wpx, it.Hpx, areaCols, areaRows)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
