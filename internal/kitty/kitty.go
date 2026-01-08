package kitty

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

type WinSizePx struct {
	Cols, Rows int
	Wpx, Hpx   int
}

func GetWinSizePx() (WinSizePx, bool) {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		return WinSizePx{}, false
	}
	if ws.Col == 0 || ws.Row == 0 {
		return WinSizePx{}, false
	}
	if ws.Xpixel == 0 || ws.Ypixel == 0 {
		return WinSizePx{Cols: int(ws.Col), Rows: int(ws.Row)}, false
	}
	return WinSizePx{Cols: int(ws.Col), Rows: int(ws.Row), Wpx: int(ws.Xpixel), Hpx: int(ws.Ypixel)}, true
}

func EncodeFileAsPNGBase64(path string) (pngBase64 string, wpx int, hpx int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, 0, err
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		return "", 0, 0, err
	}

	b := new(bytes.Buffer)
	if err := png.Encode(b, img); err != nil {
		return "", 0, 0, err
	}

	bounds := img.Bounds()
	return base64.StdEncoding.EncodeToString(b.Bytes()), bounds.Dx(), bounds.Dy(), nil
}

func Chunked(control string, b64Payload string) string {
	const maxChunk = 4096
	if b64Payload == "" {
		return ""
	}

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

// RenderCentered returns the Kitty escape sequence to delete prior images and draw this image,
// plus the cell position (startCol/startRow) where the escape should be emitted.
func RenderCentered(pngBase64 string, imgWpx int, imgHpx int, areaCols int, areaRows int) (escape string, startCol int, startRow int) {
	if areaCols <= 0 || areaRows <= 0 {
		return "", 1, 1
	}

	// Delete all visible placements (safe no-op on unsupported terminals).
	clearCmd := "\x1b_Ga=d\x1b\\"

	cols := 0
	rows := 0
	placeByCols := true

	ws, hasPixels := GetWinSizePx()
	if hasPixels && ws.Wpx > 0 && ws.Hpx > 0 && ws.Cols > 0 && ws.Rows > 0 {
		cellW := float64(ws.Wpx) / float64(ws.Cols)
		cellH := float64(ws.Hpx) / float64(ws.Rows)
		availWpx := cellW * float64(areaCols)
		availHpx := cellH * float64(areaRows)

		imgW := float64(imgWpx)
		imgH := float64(imgHpx)
		if imgW > 0 && imgH > 0 && availWpx > 0 && availHpx > 0 {
			scale := 1.0
			if imgW > availWpx || imgH > availHpx {
				scaleW := availWpx / imgW
				scaleH := availHpx / imgH
				if scaleW < scaleH {
					scale = scaleW
				} else {
					scale = scaleH
				}
				if scale > 1.0 {
					scale = 1.0
				}
			}

			dispWpx := imgW * scale
			dispHpx := imgH * scale
			cols = int(dispWpx / cellW)
			rows = int(dispHpx / cellH)
			if cols < 1 {
				cols = 1
			}
			if rows < 1 {
				rows = 1
			}
			if cols > areaCols {
				cols = areaCols
			}
			if rows > areaRows {
				rows = areaRows
			}

			wantRowsForCols := int((dispHpx / dispWpx) * float64(cols) * (cellW / cellH))
			placeByCols = wantRowsForCols <= rows
		}
	}

	if cols == 0 || rows == 0 {
		cols = areaCols
		rows = areaRows
		placeByCols = true
	}

	startCol = 1 + (areaCols-cols)/2
	startRow = 1 + (areaRows-rows)/2

	control := "a=T,t=d,f=100,C=1"
	if placeByCols {
		control = fmt.Sprintf("%s,c=%d", control, cols)
	} else {
		control = fmt.Sprintf("%s,r=%d", control, rows)
	}

	renderCmd := Chunked(control, pngBase64)
	return clearCmd + renderCmd, startCol, startRow
}
