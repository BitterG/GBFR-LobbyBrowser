package uiapp

import (
	_ "embed"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:embed icon_header.png
var headerIconPNG []byte

var (
	headerLogoOnce sync.Once
	headerLogoBmp  *ui.Bitmap
)

// headerLogoBitmap returns the lazily decoded Variant A brand emblem for the app header.
func headerLogoBitmap() *ui.Bitmap {
	headerLogoOnce.Do(func() {
		if len(headerIconPNG) == 0 {
			return
		}
		if bmp, err := ui.DecodeBitmap(headerIconPNG); err == nil {
			headerLogoBmp = bmp
		}
	})
	return headerLogoBmp
}
