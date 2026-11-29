package imagepdf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"testing"

	"github.com/m7medVision/docstomd-go/internal/formats"
	pdfdetect "github.com/m7medVision/docstomd-go/internal/pdf/detect"
	"golang.org/x/image/tiff"
)

// grayTIFF hand-builds a little-endian, uncompressed 8-bit gray TIFF with
// one image directory per page; every page is w×h with the given samples.
func grayTIFF(w, h uint32, pages ...[]byte) []byte {
	type entry struct {
		tag, typ uint16
		value    uint32
	}
	le := binary.LittleEndian
	out := le.AppendUint32([]byte("II*\x00"), 8)
	const entries = 8
	ifdSize := 2 + 12*entries + 4
	offset := 8 + ifdSize*len(pages)
	for i, samples := range pages {
		next := uint32(0)
		if i+1 < len(pages) {
			next = uint32(8 + ifdSize*(i+1))
		}
		list := []entry{
			{256, 4, w}, {257, 4, h}, {258, 3, 8}, {259, 3, 1},
			{262, 3, 1}, {273, 4, uint32(offset)}, {278, 4, h}, {279, 4, uint32(len(samples))},
		}
		out = le.AppendUint16(out, entries)
		for _, e := range list {
			out = le.AppendUint16(out, e.tag)
			out = le.AppendUint16(out, e.typ)
			out = le.AppendUint32(out, 1)
			if e.typ == 3 {
				out = le.AppendUint32(out, e.value&0xFFFF)
			} else {
				out = le.AppendUint32(out, e.value)
			}
		}
		out = le.AppendUint32(out, next)
		offset += len(samples)
	}
	for _, samples := range pages {
		out = append(out, samples...)
	}
	return out
}

func TestGrayTIFFBecomesOneScannedPage(t *testing.T) {
	samples := []byte{0, 40, 80, 120, 160, 200}
	pdf, err := ToPDF(grayTIFF(3, 2, samples), formats.TIFF)
	if err != nil {
		t.Fatalf("ToPDF: %v", err)
	}
	page := open(t, pdf)
	if page.name("ColorSpace") != "DeviceGray" || !bytes.Equal(page.samples, samples) {
		t.Errorf("image = %s %v, want DeviceGray %v", page.name("ColorSpace"), page.samples, samples)
	}
	if !slices.Equal(page.mediaBox, []float64{0, 0, 3, 2}) {
		t.Errorf("MediaBox = %v, want [0 0 3 2]", page.mediaBox)
	}
	detection := pdfdetect.FromDocument(page.doc, pdfdetect.DefaultConfig())
	if detection.Type != pdfdetect.TypeScanned || !slices.Equal(detection.PagesNeedingOCR, []int{1}) {
		t.Errorf("detection = %q %v, want scanned [1]", detection.Type, detection.PagesNeedingOCR)
	}
}

func TestDeflateRGBTIFFSamplesAreLossless(t *testing.T) {
	src := rgbGradient(9, 4)
	var buf bytes.Buffer
	if err := tiff.Encode(&buf, src, &tiff.Options{Compression: tiff.Deflate}); err != nil {
		t.Fatal(err)
	}
	pdf, err := ToPDF(buf.Bytes(), formats.TIFF)
	if err != nil {
		t.Fatalf("ToPDF: %v", err)
	}
	var want []byte
	for y := range 4 {
		for x := range 9 {
			c := src.NRGBAAt(x, y)
			want = append(want, c.R, c.G, c.B)
		}
	}
	if got := open(t, pdf).samples; !bytes.Equal(got, want) {
		t.Errorf("samples differ from the source pixels")
	}
}

func TestMultiPageTIFFIsRejected(t *testing.T) {
	data := grayTIFF(2, 1, []byte{1, 2}, []byte{3, 4})
	if _, err := ToPDF(data, formats.TIFF); !errors.Is(err, ErrMultiPage) {
		t.Fatalf("err = %v, want ErrMultiPage", err)
	}
}

func TestTIFFWithCyclicDirectoryChainIsRejected(t *testing.T) {
	data := grayTIFF(2, 1, []byte{1, 2})
	nextAt := 8 + 2 + 12*8
	binary.LittleEndian.PutUint32(data[nextAt:], 8)
	if _, err := ToPDF(data, formats.TIFF); !errors.Is(err, ErrMultiPage) {
		t.Fatalf("err = %v, want ErrMultiPage for a directory chain that loops back", err)
	}
}

func TestTruncatedTIFFIsMalformed(t *testing.T) {
	data := grayTIFF(3, 2, []byte{0, 40, 80, 120, 160, 200})
	_, err := ToPDF(data[:len(data)-4], formats.TIFF)
	var malformed *MalformedError
	if !errors.As(err, &malformed) {
		t.Fatalf("err = %v, want *MalformedError", err)
	}
}

func TestOversizedTIFFIsRejectedBeforeDecoding(t *testing.T) {
	_, err := ToPDF(grayTIFF(9000, 9000, nil), formats.TIFF)
	var limit *LimitError
	if !errors.As(err, &limit) {
		t.Fatalf("err = %v, want *LimitError from the directory alone", err)
	}
}
