// mklogo converts the original logo JPEG (white background) into a transparent PNG for internal/brand
// and writes the sized PNGs used by the web UI.
//
//	go run ./cmd/mklogo -src ../../assets/brand/fasteda-logo-original.jpg -out internal/brand/logo.png [-web DIR]
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"

	"github.com/fasteda/drive/internal/brand"
)

var (
	dark = [3]float64{43, 43, 46}
	blue = [3]float64{10, 139, 190}
)

func main() {
	src := flag.String("src", "../../assets/brand/fasteda-logo-original.jpg", "original JPEG logo")
	out := flag.String("out", "internal/brand/logo.png", "transparent PNG output")
	web := flag.String("web", "", "if set, also write mark-{32,96,256}.png (with D) and mark-plain-256.png here")
	flag.Parse()

	if *web == "" {
		f, err := os.Open(*src)
		check(err)
		defer f.Close()
		im, err := jpeg.Decode(f)
		check(err)
		// content bbox is 12..227; crop a square with 4px margin around it
		crop := image.Rect(8, 8, 232, 232)
		dst := image.NewNRGBA(image.Rect(0, 0, crop.Dx(), crop.Dy()))
		for y := 0; y < crop.Dy(); y++ {
			for x := 0; x < crop.Dx(); x++ {
				r, g, b, _ := im.At(crop.Min.X+x, crop.Min.Y+y).RGBA()
				R, G, B := float64(r>>8), float64(g>>8), float64(b>>8)
				fg := dark
				a := (255 - (0.299*R + 0.587*G + 0.114*B)) / (255 - (0.299*dark[0] + 0.587*dark[1] + 0.114*dark[2]))
				if B-R > 25 {
					fg = blue
					a = (255 - R) / (255 - blue[0])
				}
				if a < 0.06 {
					continue
				}
				if a > 1 {
					a = 1
				}
				dst.SetNRGBA(x, y, color.NRGBA{uint8(fg[0]), uint8(fg[1]), uint8(fg[2]), uint8(a*255 + 0.5)})
			}
		}
		check(writePNG(*out, dst))
		fmt.Println("wrote", *out)
		return
	}
	check(os.MkdirAll(*web, 0o755))
	for _, s := range []int{32, 96, 256} {
		p := filepath.Join(*web, fmt.Sprintf("mark-%d.png", s))
		check(os.WriteFile(p, brand.PNG(s, true), 0o644))
		fmt.Println("wrote", p)
	}
	check(os.WriteFile(filepath.Join(*web, "mark-plain-256.png"), brand.PNG(256, false), 0o644))
}

func writePNG(p string, img image.Image) error {
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
