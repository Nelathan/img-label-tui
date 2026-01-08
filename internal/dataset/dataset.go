package dataset

import (
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
)

var imageExtensions = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
}

type ImageFile struct {
	Path    string // full or relative path to image
	Display string // filename shown in UI
	TxtPath string // preferred label path
	Width   int
	Height  int
}

func ScanImages(root string) []ImageFile {
	var images []ImageFile
	entries, err := os.ReadDir(root)
	if err != nil {
		return images
	}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if !imageExtensions[ext] {
			continue
		}

		imgPath := filepath.Join(root, name)
		txtName := strings.TrimSuffix(name, ext) + ".txt"
		txtPath := filepath.Join(root, txtName)

		w, h := 0, 0
		f, err := os.Open(imgPath)
		if err == nil {
			config, _, err := image.DecodeConfig(f)
			if err == nil {
				w, h = config.Width, config.Height
			}
			_ = f.Close()
		}

		images = append(images, ImageFile{
			Path:    imgPath,
			Display: name,
			TxtPath: txtPath,
			Width:   w,
			Height:  h,
		})
	}

	return images
}

func LoadLabel(img ImageFile) (string, error) {
	content, err := os.ReadFile(img.TxtPath)
	if err == nil {
		return string(content), nil
	}
	// Fallback: image.png.txt
	altPath := img.Path + ".txt"
	content, err2 := os.ReadFile(altPath)
	if err2 == nil {
		return string(content), nil
	}
	return "", err2
}

func SaveLabel(img ImageFile, content string) error {
	return os.WriteFile(img.TxtPath, []byte(content), 0644)
}
