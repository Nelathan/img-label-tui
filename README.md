# img-label-tui

A fast terminal UI for reviewing and editing image label `.txt` files alongside image previews.

This is intended for dataset curation workflows (e.g. LoRA training datasets) where you want to quickly page through images and adjust their captions.

## Requirements

- A terminal that supports the Kitty Graphics Protocol (Ghostty works).
- Go toolchain (for building).

## Supported files

- Images: `.png`, `.jpg`, `.jpeg`
- Labels: text files next to images.

Label lookup rules:
- Preferred: `image.jpg` → `image.txt`
- Fallback: `image.jpg` → `image.jpg.txt`

## Usage

Run it in the directory that contains your images:

- Build (recommended):
	- `go build -o bin/img-label-tui ./cmd/img-label-tui`
	- `./bin/img-label-tui`
- Or run without building:
	- `go run ./cmd/img-label-tui`
	- (shim) `go run .`

## Key bindings

- `PgUp` / `Ctrl+←`: previous image
- `PgDn` / `Ctrl+→`: next image
- `Ctrl+C` or `Esc`: save and quit

Edits auto-save after ~500ms of inactivity.

## Notes

- Image rendering is done via Kitty Graphics escape sequences.
- Images are letterboxed and centered in the available top area.
- Upscaling is avoided when terminal pixel dimensions are available.
- The app preloads nearby images to reduce perceived paging latency.

## Architecture

This app follows Bubble Tea’s Model–View–Update (MVU) pattern:

- **Model** holds the file list, current index, textarea state, and an fsnotify watcher.
- **Update** handles navigation, editing, debounced saves, filesystem refresh, and background image encoding.
- **View** draws the image area (Kitty protocol) and the label editor/status footer.
