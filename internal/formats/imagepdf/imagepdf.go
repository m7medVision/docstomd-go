// Package imagepdf wraps one image as a one-page PDF, so images reach OCR
// through the PDF pipeline and every OCR provider unchanged.
package imagepdf

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"strconv"

	"github.com/m7medVision/docstomd-go/internal/formats"
	"golang.org/x/image/tiff"
)

// maxPixels bounds the decoded image (8000×8000; an A4 page at 600 dpi is
// about 35 megapixels).
const maxPixels = 8000 * 8000

// MalformedError reports an image that cannot be decoded.
type MalformedError struct {
	Format string
	Detail string
}

func (e *MalformedError) Error() string { return e.Format + ": " + e.Detail }

// LimitError reports an image whose dimensions exceed the pixel cap.
type LimitError struct {
	Detail string
}

func (e *LimitError) Error() string { return "image pixels: " + e.Detail }

// ErrMultiPage reports a TIFF holding more than one image.
var ErrMultiPage = errors.New("multi-page TIFF")

type codec struct {
	config func(io.Reader) (image.Config, error)
	decode func(io.Reader) (image.Image, error)
}

// ToPDF validates and decodes data as format f and returns a one-page PDF
// whose page is the image, one pixel per point.
func ToPDF(data []byte, f formats.Format) ([]byte, error) {
	switch f {
	case formats.PNG:
		return flate(data, f, codec{png.DecodeConfig, png.Decode})
	case formats.JPEG:
		return dct(data)
	case formats.TIFF:
		if hasNextDirectory(data) {
			return nil, ErrMultiPage
		}
		return flate(data, f, codec{tiff.DecodeConfig, tiff.Decode})
	}
	return nil, fmt.Errorf("imagepdf: %v is not an image format", f)
}

func decode(data []byte, f formats.Format, c codec) (image.Image, error) {
	cfg, err := c.config(bytes.NewReader(data))
	if err != nil {
		return nil, &MalformedError{Format: f.String(), Detail: err.Error()}
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, &MalformedError{Format: f.String(), Detail: "empty image"}
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return nil, &LimitError{Detail: fmt.Sprintf("%dx%d exceeds %d pixels", cfg.Width, cfg.Height, maxPixels)}
	}
	img, err := c.decode(bytes.NewReader(data))
	if err != nil {
		return nil, &MalformedError{Format: f.String(), Detail: err.Error()}
	}
	return img, nil
}

func flate(data []byte, f formats.Format, c codec) ([]byte, error) {
	img, err := decode(data, f, c)
	if err != nil {
		return nil, err
	}
	space, samples := flatten(img)
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	if _, err := zw.Write(samples); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	return writePDF(w, h, [6]float64{w, 0, 0, h, 0, 0}, xobject{
		width: b.Dx(), height: b.Dy(),
		dict: "/ColorSpace /" + space + " /BitsPerComponent 8 /Filter /FlateDecode",
		data: z.Bytes(),
	}), nil
}

// dct embeds a JPEG as is, after a full decode proves it readable. EXIF
// orientation is applied by the placement matrix, not by re-encoding.
func dct(data []byte) ([]byte, error) {
	img, err := decode(data, formats.JPEG, codec{jpeg.DecodeConfig, jpeg.Decode})
	if err != nil {
		return nil, err
	}
	meta := readJPEGMeta(data)
	dict := "/ColorSpace /DeviceRGB"
	switch img.ColorModel() {
	case color.GrayModel:
		dict = "/ColorSpace /DeviceGray"
	case color.CMYKModel:
		dict = "/ColorSpace /DeviceCMYK"
		if meta.adobe {
			dict += " /Decode [1 0 1 0 1 0 1 0]"
		}
	}
	b := img.Bounds()
	pageW, pageH, cm := orient(meta.orientation, float64(b.Dx()), float64(b.Dy()))
	return writePDF(pageW, pageH, cm, xobject{
		width: b.Dx(), height: b.Dy(),
		dict: dict + " /BitsPerComponent 8 /Filter /DCTDecode",
		data: data,
	}), nil
}

// orient returns the page size and the matrix that paints a w×h image so it
// shows as EXIF orientation o asks.
func orient(o int, w, h float64) (float64, float64, [6]float64) {
	switch o {
	case 2:
		return w, h, [6]float64{-w, 0, 0, h, w, 0}
	case 3:
		return w, h, [6]float64{-w, 0, 0, -h, w, h}
	case 4:
		return w, h, [6]float64{w, 0, 0, -h, 0, h}
	case 5:
		return h, w, [6]float64{0, -w, -h, 0, h, w}
	case 6:
		return h, w, [6]float64{0, -w, h, 0, 0, w}
	case 7:
		return h, w, [6]float64{0, w, h, 0, 0, 0}
	case 8:
		return h, w, [6]float64{0, w, -h, 0, h, 0}
	}
	return w, h, [6]float64{w, 0, 0, h, 0, 0}
}

// flatten returns 8-bit samples in DeviceGray for gray images, else
// DeviceRGB, compositing any alpha onto white.
func flatten(img image.Image) (string, []byte) {
	b := img.Bounds()
	switch m := img.(type) {
	case *image.Gray:
		out := make([]byte, 0, b.Dx()*b.Dy())
		for y := b.Min.Y; y < b.Max.Y; y++ {
			i := m.PixOffset(b.Min.X, y)
			out = append(out, m.Pix[i:i+b.Dx()]...)
		}
		return "DeviceGray", out
	case *image.RGBA:
		out := make([]byte, 0, 3*b.Dx()*b.Dy())
		for y := b.Min.Y; y < b.Max.Y; y++ {
			row := m.Pix[m.PixOffset(b.Min.X, y):][:4*b.Dx()]
			for i := 0; i < len(row); i += 4 {
				a := uint32(row[i+3]) * 0x101
				out = append(out, onWhite(uint32(row[i])*0x101, a), onWhite(uint32(row[i+1])*0x101, a), onWhite(uint32(row[i+2])*0x101, a))
			}
		}
		return "DeviceRGB", out
	}
	if m := img.ColorModel(); m == color.GrayModel || m == color.Gray16Model {
		out := make([]byte, 0, b.Dx()*b.Dy())
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				out = append(out, color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y)
			}
		}
		return "DeviceGray", out
	}
	out := make([]byte, 0, 3*b.Dx()*b.Dy())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			out = append(out, onWhite(r, a), onWhite(g, a), onWhite(bl, a))
		}
	}
	return "DeviceRGB", out
}

func onWhite(premultiplied, alpha uint32) byte {
	return byte((premultiplied + 0xffff - alpha) >> 8)
}

type xobject struct {
	width, height int
	dict          string
	data          []byte
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func writePDF(pageW, pageH float64, cm [6]float64, img xobject) []byte {
	content := "q"
	for _, v := range cm {
		content += " " + num(v)
	}
	content += " cm /Im0 Do Q"
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	var offsets []int
	object := func(body string, stream []byte) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n", len(offsets))
		if stream == nil {
			buf.WriteString(body + "\nendobj\n")
			return
		}
		fmt.Fprintf(&buf, "<< %s /Length %d >>\nstream\n", body, len(stream))
		buf.Write(stream)
		buf.WriteString("\nendstream\nendobj\n")
	}
	object("<< /Type /Catalog /Pages 2 0 R >>", nil)
	object("<< /Type /Pages /Kids [3 0 R] /Count 1 >>", nil)
	object(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %s %s] /Resources << /XObject << /Im0 5 0 R >> >> /Contents 4 0 R >>", num(pageW), num(pageH)), nil)
	object("", []byte(content))
	object(fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d %s", img.width, img.height, img.dict), img.data)
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return buf.Bytes()
}
