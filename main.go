package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/unix"
)

var (
	imageExtensions = map[string]bool{
		".jpg":  true,
		".jpeg": true,
		".png":  true,
	}

	// Styles
	activeStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true)
	infoStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	errorStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("196")).Bold(true)
	statusStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("250"))
)

type ImageFile struct {
	Path    string
	TxtPath string
	Content string
	Width   int
	Height  int
}

type model struct {
	files         []ImageFile
	index         int
	textInput     textarea.Model
	width         int
	height        int
	watcher       *fsnotify.Watcher
	lastKeystroke time.Time
	lastSaved     string
	err           error
	ready         bool
	imgCache      map[int]cachedImage
	navDir        int // -1 back, +1 forward
}

type fileWatchMsg fsnotify.Event
type saveMsg struct{}

type cachedImage struct {
	pngBase64 string
	wp        int
	hp        int
}

type imageEncodedMsg struct {
	idx int
	img cachedImage
	err error
}

type winSizePx struct {
	cols, rows int
	wp, hp     int
}

func kittyChunked(control string, b64Payload string) string {
	const maxChunk = 4096
	if b64Payload == "" {
		return ""
	}

	// All chunks except the last must be a multiple of 4 bytes.
	chunkSize := maxChunk
	chunkSize -= chunkSize % 4
	if chunkSize <= 0 {
		chunkSize = 4096
	}

	if len(b64Payload) <= maxChunk {
		return fmt.Sprintf("\x1b_G%s,m=0;%s\x1b\\", control, b64Payload)
	}

	var out strings.Builder
	first := true
	for len(b64Payload) > 0 {
		n := chunkSize
		if len(b64Payload) <= maxChunk {
			n = len(b64Payload)
		}
		chunk := b64Payload[:n]
		b64Payload = b64Payload[n:]

		more := 1
		if len(b64Payload) == 0 {
			more = 0
		}

		if first {
			out.WriteString(fmt.Sprintf("\x1b_G%s,m=%d;%s\x1b\\", control, more, chunk))
			first = false
			continue
		}

		out.WriteString(fmt.Sprintf("\x1b_Gm=%d;%s\x1b\\", more, chunk))
	}

	return out.String()
}

func encodeFileAsPNGBytes(path string) ([]byte, int, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, 0, err
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		return nil, 0, 0, err
	}

	b := new(bytes.Buffer)
	if err := png.Encode(b, img); err != nil {
		return nil, 0, 0, err
	}

	bounds := img.Bounds()
	return b.Bytes(), bounds.Dx(), bounds.Dy(), nil
}

func getWinSizePx() (winSizePx, bool) {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		return winSizePx{}, false
	}
	if ws.Col == 0 || ws.Row == 0 {
		return winSizePx{}, false
	}
	// ws.Xpixel/ws.Ypixel can be 0 in some terminals.
	if ws.Xpixel == 0 || ws.Ypixel == 0 {
		return winSizePx{cols: int(ws.Col), rows: int(ws.Row)}, false
	}
	return winSizePx{cols: int(ws.Col), rows: int(ws.Row), wp: int(ws.Xpixel), hp: int(ws.Ypixel)}, true
}

func (m model) imageArea() (w, h int) {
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

func (m *model) cachePut(idx int, img cachedImage) {
	if m.imgCache == nil {
		m.imgCache = make(map[int]cachedImage)
	}
	m.imgCache[idx] = img
	// Evict based on direction: keep a corridor ahead of navigation + a warm step behind.
	const baseRadius = 2
	const lookAhead = 10
	const lookBehind = 3
	const hardCap = 20

	keep := map[int]bool{}
	for d := -baseRadius; d <= baseRadius; d++ {
		k := m.index + d
		if k >= 0 && k < len(m.files) {
			keep[k] = true
		}
	}

	dir := m.navDir
	if dir == 0 {
		dir = 1
	}
	for step := 1; step <= lookAhead; step++ {
		k := m.index + dir*step
		if k >= 0 && k < len(m.files) {
			keep[k] = true
		}
	}
	for step := 1; step <= lookBehind; step++ {
		k := m.index - dir*step
		if k >= 0 && k < len(m.files) {
			keep[k] = true
		}
	}

	for k := range m.imgCache {
		if !keep[k] {
			delete(m.imgCache, k)
		}
	}

	// If still too big, drop farthest from current.
	for len(m.imgCache) > hardCap {
		farthest := -1
		maxDist := -1
		for k := range m.imgCache {
			d := k - m.index
			if d < 0 {
				d = -d
			}
			if d > maxDist {
				maxDist = d
				farthest = k
			}
		}
		if farthest == -1 {
			break
		}
		delete(m.imgCache, farthest)
	}
}

func (m model) ensureEncodedCmd(idx int) tea.Cmd {
	if idx < 0 || idx >= len(m.files) {
		return nil
	}
	if m.imgCache != nil {
		if _, ok := m.imgCache[idx]; ok {
			return nil
		}
	}
	path := m.files[idx].Path
	return func() tea.Msg {
		b, w, h, err := encodeFileAsPNGBytes(path)
		if err != nil {
			return imageEncodedMsg{idx: idx, err: err}
		}
		return imageEncodedMsg{
			idx: idx,
			img: cachedImage{pngBase64: base64.StdEncoding.EncodeToString(b), wp: w, hp: h},
		}
	}
}

func (m model) preloadCmds() tea.Cmd {
	var cmds []tea.Cmd
	// Always keep immediate neighbors warm.
	for _, idx := range []int{m.index - 1, m.index + 1} {
		if c := m.ensureEncodedCmd(idx); c != nil {
			cmds = append(cmds, c)
		}
	}
	// Prefetch ahead in the last navigation direction.
	dir := m.navDir
	if dir == 0 {
		dir = 1
	}
	for step := 2; step <= 10; step++ {
		idx := m.index + dir*step
		if c := m.ensureEncodedCmd(idx); c != nil {
			cmds = append(cmds, c)
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func main() {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		fmt.Printf("Error creating watcher: %v\n", err)
		os.Exit(1)
	}
	defer watcher.Close()

	if err := watcher.Add("."); err != nil {
		fmt.Printf("Error adding path to watcher: %v\n", err)
		os.Exit(1)
	}

	ta := textarea.New()
	ta.Placeholder = "Enter labels here..."
	ta.Focus()
	ta.CharLimit = 0 // Unlimited
	ta.SetHeight(3)
	ta.ShowLineNumbers = false

	m := model{
		files:     scanImages("."),
		textInput: ta,
		watcher:   watcher,
		imgCache:  make(map[int]cachedImage),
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
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				_ = err
			}
		}
	}()

	if _, err := p.Run(); err != nil {
		fmt.Printf("Error running program: %v\n", err)
		os.Exit(1)
	}
}

func scanImages(root string) []ImageFile {
	var images []ImageFile
	entries, err := os.ReadDir(root)
	if err != nil {
		return images
	}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if imageExtensions[ext] {
			// Convention: image.png -> image.txt
			txtPath := strings.TrimSuffix(e.Name(), ext) + ".txt"

			w, h := 0, 0
			f, err := os.Open(e.Name())
			if err == nil {
				config, _, err := image.DecodeConfig(f)
				if err == nil {
					w, h = config.Width, config.Height
				}
				f.Close()
			}

			images = append(images, ImageFile{
				Path:    e.Name(),
				TxtPath: txtPath,
				Width:   w,
				Height:  h,
			})
		}
	}
	return images
}

func (m *model) loadFileContent(idx int) {
	if idx < 0 || idx >= len(m.files) {
		return
	}

	// Try image.txt first, fallback to image.ext.txt
	content, err := os.ReadFile(m.files[idx].TxtPath)
	if err != nil {
		// Fallback check: image.png.txt
		altPath := m.files[idx].Path + ".txt"
		content, err = os.ReadFile(altPath)
		if err != nil {
			m.files[idx].Content = ""
			if !os.IsNotExist(err) {
				m.err = fmt.Errorf("read txt: %v", err)
			}
		} else {
			m.files[idx].Content = string(content)
			m.err = nil
		}
	} else {
		m.files[idx].Content = string(content)
		m.err = nil
	}
	m.textInput.SetValue(m.files[idx].Content)
	m.lastSaved = m.files[idx].Content
	// Move cursor to end
	m.textInput.SetCursor(len(m.files[idx].Content))
}

func (m *model) saveCurrent() {
	if m.index < 0 || m.index >= len(m.files) {
		return
	}
	file := m.files[m.index]
	content := m.textInput.Value()

	if content == m.lastSaved {
		return
	}

	m.files[m.index].Content = content
	err := os.WriteFile(file.TxtPath, []byte(content), 0644)
	if err != nil {
		m.err = fmt.Errorf("save failed: %v", err)
	} else {
		m.err = nil
		m.lastSaved = content
	}
}

func (m model) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, m.ensureEncodedCmd(m.index), m.preloadCmds())
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.textInput.SetWidth(msg.Width)
		m.ready = true
		// Size change changes desired preview; drop cache and prefetch again.
		m.imgCache = make(map[int]cachedImage)
		cmd = tea.Batch(cmd, m.ensureEncodedCmd(m.index), m.preloadCmds())

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "esc":
			m.saveCurrent()
			return m, tea.Quit
		case "pgup":
			m.saveCurrent()
			if m.index > 0 {
				m.navDir = -1
				m.index--
				m.loadFileContent(m.index)
				cmd = tea.Batch(cmd, m.ensureEncodedCmd(m.index), m.preloadCmds())
			}
		case "pgdown":
			m.saveCurrent()
			if m.index < len(m.files)-1 {
				m.navDir = 1
				m.index++
				m.loadFileContent(m.index)
				cmd = tea.Batch(cmd, m.ensureEncodedCmd(m.index), m.preloadCmds())
			}
		case "ctrl+left":
			m.saveCurrent()
			if m.index > 0 {
				m.navDir = -1
				m.index--
				m.loadFileContent(m.index)
				cmd = tea.Batch(cmd, m.ensureEncodedCmd(m.index), m.preloadCmds())
			}
		case "ctrl+right":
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
			cmd = tea.Batch(cmd, tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg {
				return saveMsg{}
			}))
		}

	case saveMsg:
		if time.Since(m.lastKeystroke) >= 500*time.Millisecond {
			m.saveCurrent()
		}

	case fileWatchMsg:
		event := fsnotify.Event(msg)
		if event.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
			currentFile := ""
			if m.index < len(m.files) {
				currentFile = m.files[m.index].Path
			}

			m.files = scanImages(".")

			found := false
			for i, f := range m.files {
				if f.Path == currentFile {
					m.index = i
					found = true
					break
				}
			}
			if !found && len(m.files) > 0 {
				m.index = 0
				m.loadFileContent(0)
				m.imgCache = make(map[int]cachedImage)
				cmd = tea.Batch(cmd, m.ensureEncodedCmd(m.index), m.preloadCmds())
			}
		}

	case imageEncodedMsg:
		if msg.err != nil {
			// Keep prior error if present, but surface encoding errors for debugging.
			m.err = fmt.Errorf("image encode: %v", msg.err)
			break
		}
		m.cachePut(msg.idx, msg.img)
	}

	return m, cmd
}

func (m model) viewImage(availableWidth, availableHeight int) (img string, startCol int, startRow int) {
	if len(m.files) == 0 {
		return "", 1, 1
	}
	if availableWidth <= 0 || availableHeight <= 0 {
		return "", 1, 1
	}

	cached, ok := m.imgCache[m.index]
	if !ok || cached.pngBase64 == "" {
		// Not yet encoded; caller should have scheduled encoding.
		return "", 1, 1
	}

	// Delete all visible placements (safe no-op on unsupported terminals).
	clearCmd := "\x1b_Ga=d\x1b\\"

	// Compute how big the image should be in cells, without upscaling.
	// If we can get pixel dimensions of the terminal, we only scale down when needed.
	cols := 0
	rows := 0
	placeByCols := true

	ws, hasPixels := getWinSizePx()
	if hasPixels && ws.wp > 0 && ws.hp > 0 && ws.cols > 0 && ws.rows > 0 {
		cellW := float64(ws.wp) / float64(ws.cols)
		cellH := float64(ws.hp) / float64(ws.rows)
		availWpx := cellW * float64(availableWidth)
		availHpx := cellH * float64(availableHeight)

		imgWpx := float64(cached.wp)
		imgHpx := float64(cached.hp)
		if imgWpx > 0 && imgHpx > 0 && availWpx > 0 && availHpx > 0 {
			scale := 1.0
			if imgWpx > availWpx || imgHpx > availHpx {
				scaleW := availWpx / imgWpx
				scaleH := availHpx / imgHpx
				if scaleW < scaleH {
					scale = scaleW
				} else {
					scale = scaleH
				}
				if scale > 1.0 {
					scale = 1.0
				}
			}

			dispWpx := imgWpx * scale
			dispHpx := imgHpx * scale
			cols = int(dispWpx / cellW)
			rows = int(dispHpx / cellH)
			if cols < 1 {
				cols = 1
			}
			if rows < 1 {
				rows = 1
			}
			if cols > availableWidth {
				cols = availableWidth
			}
			if rows > availableHeight {
				rows = availableHeight
			}

			// To preserve aspect ratio without distortion, specify only the tighter constraint.
			// Compare what the other dimension would be if we pick cols vs rows.
			wantRowsForCols := int((dispHpx / dispWpx) * float64(cols) * (cellW / cellH))
			if wantRowsForCols <= rows {
				placeByCols = true
			} else {
				placeByCols = false
			}
		}
	}

	if cols == 0 || rows == 0 {
		// Fallback: letterbox to fit area, preserve aspect ratio using only c or r.
		cols = availableWidth
		rows = availableHeight
		placeByCols = true
	}

	startCol = 1 + (availableWidth-cols)/2
	startRow = 1 + (availableHeight-rows)/2

	control := "a=T,t=d,f=100,C=1"
	if placeByCols {
		control = fmt.Sprintf("%s,c=%d", control, cols)
	} else {
		control = fmt.Sprintf("%s,r=%d", control, rows)
	}

	renderCmd := kittyChunked(control, cached.pngBase64)
	return clearCmd + renderCmd, startCol, startRow
}

func (m model) View() string {
	if !m.ready {
		return "Initializing..."
	}
	if len(m.files) == 0 {
		return "No images in current directory."
	}

	_, topHeight := m.imageArea()

	statusLine := fmt.Sprintf(" %s %s [%d/%d]",
		activeStyle.Render("󰉏"),
		statusStyle.Render(m.files[m.index].Path),
		m.index+1, len(m.files))

	if m.err != nil {
		statusLine += " " + errorStyle.Render(fmt.Sprintf("󰅚 %v", m.err))
	}

	// Styles
	fullWidth := lipgloss.NewStyle().Width(m.width)

	statusView := fullWidth.Render(statusLine)
	inputView := fullWidth.Render(m.textInput.View())
	helpView := fullWidth.Render(infoStyle.Render(" Ctrl+←/→: Nav | Ctrl+C: Quit"))

	footer := lipgloss.JoinVertical(lipgloss.Left, statusView, inputView, helpView)

	if topHeight == 0 {
		return footer
	}

	imgStr, startCol, startRow := m.viewImage(m.width, topHeight)

	// Build a stable top area using only text (newlines/spaces) so Bubble Tea's renderer stays sane.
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
