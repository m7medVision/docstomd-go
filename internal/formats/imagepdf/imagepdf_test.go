package imagepdf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"github.com/m7medVision/docstomd-go/internal/formats"
	pdfdetect "github.com/m7medVision/docstomd-go/internal/pdf/detect"
	"github.com/m7medVision/docstomd-go/internal/pdf/parse"
)

type wrappedPage struct {
	doc      *parse.Document
	mediaBox []float64
	image    *parse.Stream
	samples  []byte
	cm       []float64
}

func number(t *testing.T, v any) float64 {
	t.Helper()
	switch n := v.(type) {
	case int64:
		return float64(n)
	case float64:
		return n
	}
	t.Fatalf("not a number: %#v", v)
	return 0
}

var cmPattern = regexp.MustCompile(`(-?[\d.]+) (-?[\d.]+) (-?[\d.]+) (-?[\d.]+) (-?[\d.]+) (-?[\d.]+) cm\s+/Im0 Do`)

func open(t *testing.T, pdf []byte) wrappedPage {
	t.Helper()
	doc, err := parse.Parse(pdf)
	if err != nil {
		t.Fatalf("wrapped PDF does not parse: %v", err)
	}
	pages := doc.Pages()
	if len(pages) != 1 {
		t.Fatalf("wrapped PDF has %d pages, want 1", len(pages))
	}
	dict := doc.PageDict(pages[0])
	var page wrappedPage
	page.doc = doc
	for _, v := range doc.Resolve(dict["MediaBox"]).([]any) {
		page.mediaBox = append(page.mediaBox, number(t, doc.Resolve(v)))
	}
	for _, scope := range doc.PageResources(pages[0]) {
		xobjects, ok := doc.Resolve(scope["XObject"]).(map[string]any)
		if !ok {
			continue
		}
		ref, ok := xobjects["Im0"].(parse.Ref)
		if !ok {
			t.Fatal("/Im0 is not an indirect reference")
		}
		obj, err := doc.GetObject(ref.Num)
		if err != nil {
			t.Fatal(err)
		}
		page.image = obj.(*parse.Stream)
	}
	if page.image == nil {
		t.Fatal("page has no /Im0 image XObject")
	}
	if data, ok := doc.StreamData(page.image); ok {
		page.samples = data
	}
	var content []byte
	for _, ref := range doc.PageContents(pages[0]) {
		obj, err := doc.GetObject(ref.Num)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := doc.StreamData(obj)
		content = append(content, data...)
	}
	m := cmPattern.FindSubmatch(content)
	if m == nil {
		t.Fatalf("content stream %q paints no /Im0 through a cm matrix", content)
	}
	for _, s := range m[1:] {
		f, err := strconv.ParseFloat(string(s), 64)
		if err != nil {
			t.Fatal(err)
		}
		page.cm = append(page.cm, f)
	}
	return page
}

func (p wrappedPage) name(key string) string {
	n, _ := p.doc.Resolve(p.image.Dict[key]).(parse.Name)
	return string(n)
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func rgbGradient(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x * 5), uint8(y * 7), uint8(x + y), 255})
		}
	}
	return img
}

func TestPNGBecomesOneScannedPage(t *testing.T) {
	pdf, err := ToPDF(encodePNG(t, rgbGradient(40, 30)), formats.PNG)
	if err != nil {
		t.Fatalf("ToPDF: %v", err)
	}
	page := open(t, pdf)
	if !slices.Equal(page.mediaBox, []float64{0, 0, 40, 30}) {
		t.Errorf("MediaBox = %v, want [0 0 40 30] (one pixel per point)", page.mediaBox)
	}
	if !slices.Equal(page.cm, []float64{40, 0, 0, 30, 0, 0}) {
		t.Errorf("cm = %v, want the image stretched over the whole page", page.cm)
	}
	detection := pdfdetect.FromDocument(page.doc, pdfdetect.DefaultConfig())
	if detection.Type != pdfdetect.TypeScanned {
		t.Errorf("detector type = %q, want scanned", detection.Type)
	}
	if !slices.Equal(detection.PagesNeedingOCR, []int{1}) {
		t.Errorf("pages needing OCR = %v, want [1]", detection.PagesNeedingOCR)
	}
	if len(detection.OCRReasonsByPage) != 1 || !slices.Equal(detection.OCRReasonsByPage[0].Reasons, []string{pdfdetect.ReasonScanned}) {
		t.Errorf("reasons = %+v, want page 1 scanned", detection.OCRReasonsByPage)
	}
}

func TestRGBPNGSamplesAreLossless(t *testing.T) {
	src := rgbGradient(7, 5)
	pdf, err := ToPDF(encodePNG(t, src), formats.PNG)
	if err != nil {
		t.Fatalf("ToPDF: %v", err)
	}
	page := open(t, pdf)
	if page.name("ColorSpace") != "DeviceRGB" || number(t, page.image.Dict["BitsPerComponent"]) != 8 {
		t.Fatalf("image dict = %v, want 8-bit DeviceRGB", page.image.Dict)
	}
	if number(t, page.image.Dict["Width"]) != 7 || number(t, page.image.Dict["Height"]) != 5 {
		t.Errorf("image size = %vx%v, want 7x5", page.image.Dict["Width"], page.image.Dict["Height"])
	}
	var want []byte
	for y := range 5 {
		for x := range 7 {
			c := src.NRGBAAt(x, y)
			want = append(want, c.R, c.G, c.B)
		}
	}
	if !bytes.Equal(page.samples, want) {
		t.Errorf("samples differ from the source pixels:\n got %v\nwant %v", page.samples, want)
	}
}

func TestGrayPNGStaysGray(t *testing.T) {
	src := image.NewGray(image.Rect(0, 0, 3, 2))
	copy(src.Pix, []byte{0, 50, 100, 150, 200, 250})
	pdf, err := ToPDF(encodePNG(t, src), formats.PNG)
	if err != nil {
		t.Fatalf("ToPDF: %v", err)
	}
	page := open(t, pdf)
	if page.name("ColorSpace") != "DeviceGray" {
		t.Errorf("ColorSpace = %q, want DeviceGray", page.name("ColorSpace"))
	}
	if !bytes.Equal(page.samples, src.Pix) {
		t.Errorf("samples = %v, want %v", page.samples, src.Pix)
	}
}

func TestTransparentPNGIsFlattenedOntoWhite(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 3, 1))
	src.SetNRGBA(0, 0, color.NRGBA{255, 0, 0, 0})
	src.SetNRGBA(1, 0, color.NRGBA{0, 0, 0, 255})
	src.SetNRGBA(2, 0, color.NRGBA{0, 0, 0, 128})
	pdf, err := ToPDF(encodePNG(t, src), formats.PNG)
	if err != nil {
		t.Fatalf("ToPDF: %v", err)
	}
	got := open(t, pdf).samples
	want := []byte{255, 255, 255, 0, 0, 0, 127, 127, 127}
	if !bytes.Equal(got, want) {
		t.Errorf("samples = %v, want %v (transparent → white, half black → mid gray)", got, want)
	}
}

func TestPalettedPNGBecomesRGB(t *testing.T) {
	palette := color.Palette{color.RGBA{10, 20, 30, 255}, color.RGBA{200, 100, 0, 255}}
	src := image.NewPaletted(image.Rect(0, 0, 2, 1), palette)
	src.Pix = []byte{1, 0}
	pdf, err := ToPDF(encodePNG(t, src), formats.PNG)
	if err != nil {
		t.Fatalf("ToPDF: %v", err)
	}
	if got, want := open(t, pdf).samples, []byte{200, 100, 0, 10, 20, 30}; !bytes.Equal(got, want) {
		t.Errorf("samples = %v, want %v", got, want)
	}
}

func TestTruncatedPNGIsMalformed(t *testing.T) {
	data := encodePNG(t, rgbGradient(20, 20))
	_, err := ToPDF(data[:len(data)/2], formats.PNG)
	var malformed *MalformedError
	if !errors.As(err, &malformed) {
		t.Fatalf("err = %v, want *MalformedError", err)
	}
}

func pngHeaderOnly(width, height uint32) []byte {
	ihdr := []byte("IHDR")
	ihdr = binary.BigEndian.AppendUint32(ihdr, width)
	ihdr = binary.BigEndian.AppendUint32(ihdr, height)
	ihdr = append(ihdr, 8, 2, 0, 0, 0)
	out := []byte("\x89PNG\r\n\x1a\n")
	out = binary.BigEndian.AppendUint32(out, uint32(len(ihdr)-4))
	out = append(out, ihdr...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(ihdr))
}

func TestOversizedImageIsRejectedBeforeDecoding(t *testing.T) {
	_, err := ToPDF(pngHeaderOnly(8000, 8001), formats.PNG)
	var limit *LimitError
	if !errors.As(err, &limit) {
		t.Fatalf("err = %v, want *LimitError from the header alone", err)
	}
}

func TestImageAtThePixelCapIsNotALimitError(t *testing.T) {
	_, err := ToPDF(pngHeaderOnly(8000, 8000), formats.PNG)
	var limit *LimitError
	if errors.As(err, &limit) {
		t.Fatalf("8000x8000 is within the cap, got %v", err)
	}
}
