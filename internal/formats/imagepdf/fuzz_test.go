package imagepdf

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/m7medVision/docstomd-go/internal/formats"
	"github.com/m7medVision/docstomd-go/internal/pdf/parse"
	"golang.org/x/image/tiff"
)

func FuzzImagePDF(f *testing.F) {
	img := rgbGradient(6, 4)
	var p, j, tf bytes.Buffer
	if err := png.Encode(&p, img); err != nil {
		f.Fatal(err)
	}
	if err := jpeg.Encode(&j, img, nil); err != nil {
		f.Fatal(err)
	}
	if err := tiff.Encode(&tf, img, &tiff.Options{Compression: tiff.Deflate}); err != nil {
		f.Fatal(err)
	}
	f.Add(p.Bytes())
	f.Add(j.Bytes())
	f.Add(tf.Bytes())
	f.Add(grayTIFF(2, 1, []byte{1, 2}, []byte{3, 4}))
	f.Add(withEXIFOrientation(j.Bytes(), binary.BigEndian, 6))
	f.Add(pngHeaderOnly(8000, 8001))
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, format := range []formats.Format{formats.PNG, formats.JPEG, formats.TIFF} {
			pdf, err := ToPDF(data, format)
			if err != nil {
				continue
			}
			doc, err := parse.Parse(pdf)
			if err != nil {
				t.Fatalf("%v: wrapped PDF does not parse: %v", format, err)
			}
			if n := len(doc.Pages()); n != 1 {
				t.Fatalf("%v: wrapped PDF has %d pages", format, n)
			}
		}
	})
}
