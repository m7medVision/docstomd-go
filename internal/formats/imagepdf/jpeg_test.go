package imagepdf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/m7medVision/docstomd-go/internal/formats"
	pdfdetect "github.com/m7medVision/docstomd-go/internal/pdf/detect"
)

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// withEXIFOrientation inserts an APP1 Exif segment holding one IFD0 entry,
// Orientation, right after the SOI marker.
func withEXIFOrientation(data []byte, order binary.AppendByteOrder, orientation uint16) []byte {
	tiff := []byte("II")
	if order == binary.BigEndian {
		tiff = []byte("MM")
	}
	tiff = order.AppendUint16(tiff, 42)
	tiff = order.AppendUint32(tiff, 8)
	tiff = order.AppendUint16(tiff, 1)
	tiff = order.AppendUint16(tiff, 0x0112)
	tiff = order.AppendUint16(tiff, 3)
	tiff = order.AppendUint32(tiff, 1)
	tiff = order.AppendUint16(tiff, orientation)
	tiff = order.AppendUint16(tiff, 0)
	tiff = order.AppendUint32(tiff, 0)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	segment := binary.BigEndian.AppendUint16([]byte{0xFF, 0xE1}, uint16(len(payload)+2))
	return slices.Concat(data[:2], segment, payload, data[2:])
}

func TestJPEGIsEmbeddedUnchanged(t *testing.T) {
	data := encodeJPEG(t, rgbGradient(40, 30))
	pdf, err := ToPDF(data, formats.JPEG)
	if err != nil {
		t.Fatalf("ToPDF: %v", err)
	}
	page := open(t, pdf)
	if page.name("Filter") != "DCTDecode" || page.name("ColorSpace") != "DeviceRGB" {
		t.Errorf("image dict = %v, want DCTDecode DeviceRGB", page.image.Dict)
	}
	if !bytes.Equal(page.image.Raw, data) {
		t.Error("JPEG bytes were re-encoded; want them embedded as is")
	}
	if !slices.Equal(page.mediaBox, []float64{0, 0, 40, 30}) {
		t.Errorf("MediaBox = %v, want [0 0 40 30]", page.mediaBox)
	}
	detection := pdfdetect.FromDocument(page.doc, pdfdetect.DefaultConfig())
	if detection.Type != pdfdetect.TypeScanned || !slices.Equal(detection.PagesNeedingOCR, []int{1}) {
		t.Errorf("detection = %q %v, want scanned [1]", detection.Type, detection.PagesNeedingOCR)
	}
}

func TestGrayJPEGIsDeviceGray(t *testing.T) {
	pdf, err := ToPDF(encodeJPEG(t, image.NewGray(image.Rect(0, 0, 8, 8))), formats.JPEG)
	if err != nil {
		t.Fatalf("ToPDF: %v", err)
	}
	if got := open(t, pdf).name("ColorSpace"); got != "DeviceGray" {
		t.Errorf("ColorSpace = %q, want DeviceGray", got)
	}
}

func TestAdobeCMYKJPEGGetsInvertedDecode(t *testing.T) {
	data, err := os.ReadFile("testdata/cmyk.jpeg")
	if err != nil {
		t.Fatal(err)
	}
	pdf, err := ToPDF(data, formats.JPEG)
	if err != nil {
		t.Fatalf("ToPDF: %v", err)
	}
	page := open(t, pdf)
	if page.name("ColorSpace") != "DeviceCMYK" {
		t.Fatalf("ColorSpace = %q, want DeviceCMYK", page.name("ColorSpace"))
	}
	var decode []float64
	for _, v := range page.doc.Resolve(page.image.Dict["Decode"]).([]any) {
		decode = append(decode, number(t, v))
	}
	if !slices.Equal(decode, []float64{1, 0, 1, 0, 1, 0, 1, 0}) {
		t.Errorf("Decode = %v, want inverted [1 0 1 0 1 0 1 0] for Adobe CMYK", decode)
	}
}

func TestTruncatedJPEGIsMalformed(t *testing.T) {
	data := encodeJPEG(t, rgbGradient(64, 64))
	_, err := ToPDF(data[:len(data)/2], formats.JPEG)
	var malformed *MalformedError
	if !errors.As(err, &malformed) {
		t.Fatalf("err = %v, want *MalformedError", err)
	}
}

// displayed renders the stored image's pixel labels as the page shows them:
// each page pixel centre is mapped back through cm to a stored pixel.
func displayed(t *testing.T, page wrappedPage, storedW, storedH int) [][]string {
	t.Helper()
	labels := "abcdefghijklmnop"
	a, b, c, d, e, f := page.cm[0], page.cm[1], page.cm[2], page.cm[3], page.cm[4], page.cm[5]
	det := a*d - b*c
	pw, ph := int(page.mediaBox[2]), int(page.mediaBox[3])
	rows := make([][]string, ph)
	for j := range ph {
		for i := range pw {
			X, Y := float64(i)+0.5-e, float64(ph)-(float64(j)+0.5)-f
			u := (d*X - c*Y) / det
			v := (-b*X + a*Y) / det
			x, y := int(math.Floor(u*float64(storedW))), int(math.Floor((1-v)*float64(storedH)))
			if x < 0 || x >= storedW || y < 0 || y >= storedH {
				t.Fatalf("page pixel (%d,%d) maps outside the image", i, j)
			}
			rows[j] = append(rows[j], string(labels[y*storedW+x]))
		}
	}
	return rows
}

func TestEXIFOrientationIsApplied(t *testing.T) {
	// Stored 3x2 image, labelled by stored position:
	//   a b c
	//   d e f
	cases := []struct {
		orientation uint16
		want        [][]string
	}{
		{1, [][]string{{"a", "b", "c"}, {"d", "e", "f"}}},
		{2, [][]string{{"c", "b", "a"}, {"f", "e", "d"}}},
		{3, [][]string{{"f", "e", "d"}, {"c", "b", "a"}}},
		{4, [][]string{{"d", "e", "f"}, {"a", "b", "c"}}},
		{5, [][]string{{"a", "d"}, {"b", "e"}, {"c", "f"}}},
		{6, [][]string{{"d", "a"}, {"e", "b"}, {"f", "c"}}},
		{7, [][]string{{"f", "c"}, {"e", "b"}, {"d", "a"}}},
		{8, [][]string{{"c", "f"}, {"b", "e"}, {"a", "d"}}},
	}
	stored := encodeJPEG(t, image.NewRGBA(image.Rect(0, 0, 3, 2)))
	for _, order := range []binary.AppendByteOrder{binary.LittleEndian, binary.BigEndian} {
		for _, tc := range cases {
			t.Run(order.String()+"/"+string(rune('0'+tc.orientation)), func(t *testing.T) {
				data := withEXIFOrientation(stored, order, tc.orientation)
				pdf, err := ToPDF(data, formats.JPEG)
				if err != nil {
					t.Fatalf("ToPDF: %v", err)
				}
				page := open(t, pdf)
				if !bytes.Equal(page.image.Raw, data) {
					t.Error("orientation must not re-encode the JPEG")
				}
				if got := displayed(t, page, 3, 2); !slices.EqualFunc(got, tc.want, slices.Equal) {
					t.Errorf("page shows %v, want %v", got, tc.want)
				}
			})
		}
	}
}

func TestUnreadableEXIFFallsBackToUpright(t *testing.T) {
	stored := encodeJPEG(t, image.NewRGBA(image.Rect(0, 0, 3, 2)))
	cases := map[string][]byte{
		"orientation out of range": withEXIFOrientation(stored, binary.LittleEndian, 9),
		"truncated exif payload": func() []byte {
			full := withEXIFOrientation(stored, binary.LittleEndian, 6)
			seg := slices.Clone(full[:2+4+10])
			binary.BigEndian.PutUint16(seg[4:], 12)
			return slices.Concat(seg, stored[2:])
		}(),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			pdf, err := ToPDF(data, formats.JPEG)
			if err != nil {
				t.Fatalf("ToPDF: %v", err)
			}
			page := open(t, pdf)
			if !slices.Equal(page.cm, []float64{3, 0, 0, 2, 0, 0}) {
				t.Errorf("cm = %v, want upright [3 0 0 2 0 0]", page.cm)
			}
		})
	}
}
