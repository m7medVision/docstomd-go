package docstomd

import (
	"bytes"
	"context"
	"errors"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"slices"
	"strings"
	"testing"

	"github.com/m7medVision/docstomd-go/internal/pdf/parse"
	"golang.org/x/image/tiff"
)

type imageInput struct {
	name   string
	format Format
	data   []byte
}

func imageInputs(t *testing.T) []imageInput {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	var pngBuf, jpegBuf, tiffBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpegBuf, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := tiff.Encode(&tiffBuf, img, nil); err != nil {
		t.Fatal(err)
	}
	return []imageInput{
		{"png", FormatPNG, pngBuf.Bytes()},
		{"jpeg", FormatJPEG, jpegBuf.Bytes()},
		{"tiff", FormatTIFF, tiffBuf.Bytes()},
	}
}

// recordingProvider answers every requested page with fixed OCR output and
// keeps each call's document and pages.
type recordingProvider struct {
	result OCRPageResult
	err    error
	docs   [][]byte
	calls  [][]int
}

func (p *recordingProvider) Name() string         { return "recording" }
func (p *recordingProvider) EstPageCost() float64 { return 0.002 }

func (p *recordingProvider) Recognize(ctx context.Context, doc OCRDocument, pages []int) ([]OCRPageResult, error) {
	p.docs = append(p.docs, doc.Bytes)
	p.calls = append(p.calls, append([]int{}, pages...))
	if p.err != nil {
		return nil, p.err
	}
	var out []OCRPageResult
	for _, page := range pages {
		r := p.result
		r.Page = page
		out = append(out, r)
	}
	return out, nil
}

func markdownProvider(md string) *recordingProvider {
	return &recordingProvider{result: OCRPageResult{Markdown: md, Confidence: 0.95}}
}

func TestConvertImageAutoOCRsItAsOneScannedPage(t *testing.T) {
	for _, in := range imageInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			provider := markdownProvider("# Receipt\n\nTotal 12.50")
			result, err := Convert(context.Background(), bytes.NewReader(in.data), Options{OCR: OCROptions{Mode: OCRAuto, Provider: provider}})
			if err != nil {
				t.Fatalf("Convert: %v", err)
			}
			if !slices.EqualFunc(provider.calls, [][]int{{1}}, slices.Equal) {
				t.Fatalf("provider calls = %v, want one call for page [1]", provider.calls)
			}
			doc, err := parse.Parse(provider.docs[0])
			if err != nil || len(doc.Pages()) != 1 {
				t.Fatalf("provider got a document that is not a one-page PDF (err %v)", err)
			}
			if result.Markdown != "# Receipt\n\nTotal 12.50" {
				t.Errorf("markdown = %q", result.Markdown)
			}
			if result.Format != in.format || result.PageCount != 1 {
				t.Errorf("format, pages = %v, %d; want %v, 1", result.Format, result.PageCount, in.format)
			}
			if !slices.Equal(result.PagesNeedingOCR, []int{1}) {
				t.Errorf("pages needing OCR = %v, want [1]", result.PagesNeedingOCR)
			}
			if !slices.Equal(result.OCRReasons[1], []string{"scanned"}) || len(result.OCRReasons) != 1 {
				t.Errorf("reasons = %v, want {1: [scanned]}", result.OCRReasons)
			}
			if result.OCRCost == nil || result.OCRCost.Provider != "recording" || result.OCRCost.PagesBilled != 1 || !slices.Equal(result.OCRCost.BilledPages, []int{1}) {
				t.Errorf("cost = %+v, want 1 page billed by recording", result.OCRCost)
			}
			if len(result.NeedsReview) != 0 || len(result.LostContentPages) != 0 {
				t.Errorf("needs review %v, lost %v; want none", result.NeedsReview, result.LostContentPages)
			}
		})
	}
}

func TestConvertImageWithOCROffNeedsOCR(t *testing.T) {
	for _, in := range imageInputs(t) {
		t.Run(in.name, func(t *testing.T) {
			_, err := Convert(context.Background(), bytes.NewReader(in.data), Options{})
			var e *Error
			if !errors.As(err, &e) || e.Code != CodeNeedsOcr {
				t.Fatalf("err = %v, want needsOcr", err)
			}
			if !slices.Equal(e.Pages, []int{1}) || e.PageCount != 1 {
				t.Errorf("needsOcr pages = %v of %d, want [1] of 1", e.Pages, e.PageCount)
			}
		})
	}
}

func TestConvertImageForceOCRsTheOnePage(t *testing.T) {
	provider := markdownProvider("forced text")
	result, err := Convert(context.Background(), bytes.NewReader(imageInputs(t)[0].data), Options{OCR: OCROptions{Mode: OCRForce, Provider: provider}})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if !slices.EqualFunc(provider.calls, [][]int{{1}}, slices.Equal) || result.Markdown != "forced text" {
		t.Errorf("calls %v, markdown %q; want one call for [1] and the OCR text", provider.calls, result.Markdown)
	}
}

func TestConvertImageDryRunReportsOnePageWithoutCalling(t *testing.T) {
	provider := markdownProvider("never")
	result, err := Convert(context.Background(), bytes.NewReader(imageInputs(t)[1].data), Options{OCR: OCROptions{Mode: OCRAuto, Provider: provider, DryRun: true}})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if len(provider.calls) != 0 {
		t.Errorf("dry run called the provider %d times", len(provider.calls))
	}
	if result.OCRCost == nil || !result.OCRCost.DryRun || result.OCRCost.PagesBilled != 1 || result.OCRCost.EstimatedCostUSD != 0.002 {
		t.Errorf("cost = %+v, want a dry run of 1 page at 0.002", result.OCRCost)
	}
	if result.Markdown != "" {
		t.Errorf("markdown = %q, want empty: an image has no native text", result.Markdown)
	}
}

func TestConvertImageWeakOCRIsFlaggedForReview(t *testing.T) {
	provider := &recordingProvider{result: OCRPageResult{Markdown: "x", Confidence: 0.1}}
	result, err := Convert(context.Background(), bytes.NewReader(imageInputs(t)[0].data), Options{OCR: OCROptions{Mode: OCRAuto, Provider: provider}})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if result.Markdown != "" || !slices.Equal(result.NeedsReview, []int{1}) {
		t.Errorf("markdown %q, needs review %v; want empty and [1]", result.Markdown, result.NeedsReview)
	}
}

func TestConvertImageRendersLineResults(t *testing.T) {
	provider := &recordingProvider{result: OCRPageResult{
		Width: 64, Height: 48,
		Lines: []OCRLine{
			{Text: "Invoice 42", Box: OCRRect{X0: 4, Y0: 4, X1: 60, Y1: 14}, Confidence: 0.9},
			{Text: "Paid in full", Box: OCRRect{X0: 4, Y0: 20, X1: 60, Y1: 30}, Confidence: 0.9},
		},
	}}
	result, err := Convert(context.Background(), bytes.NewReader(imageInputs(t)[2].data), Options{OCR: OCROptions{Mode: OCRAuto, Provider: provider}})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if !strings.Contains(result.Markdown, "Invoice 42") || !strings.Contains(result.Markdown, "Paid in full") {
		t.Errorf("markdown = %q, want both recognized lines", result.Markdown)
	}
	if strings.Index(result.Markdown, "Invoice 42") > strings.Index(result.Markdown, "Paid in full") {
		t.Errorf("markdown = %q, want lines in top-to-bottom order", result.Markdown)
	}
}

func TestConvertImageSharesTheRunBudgetWithPDFs(t *testing.T) {
	run := &OCRRun{}
	opts := Options{OCR: OCROptions{Mode: OCRAuto, MaxPagesPerRun: 2, Run: run}}
	opts.OCR.Provider = markdownProvider("pdf page")
	if _, err := Convert(context.Background(), bytes.NewReader(scannedFixture(t)), opts); err != nil {
		t.Fatalf("Convert pdf: %v", err)
	}
	provider := markdownProvider("never")
	opts.OCR.Provider = provider
	result, err := Convert(context.Background(), bytes.NewReader(imageInputs(t)[0].data), opts)
	if err != nil {
		t.Fatalf("Convert image: %v", err)
	}
	if len(provider.calls) != 0 {
		t.Errorf("image was sent to OCR after the run budget was spent: %v", provider.calls)
	}
	if result.OCRCost == nil || !result.OCRCost.Truncated || !slices.Equal(result.NeedsReview, []int{1}) || result.Markdown != "" {
		t.Errorf("cost %+v, needs review %v, markdown %q; want truncated, [1], empty", result.OCRCost, result.NeedsReview, result.Markdown)
	}
}

func TestConvertImageProviderFailuresKeepTheirCodes(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want ErrorCode
	}{
		{"missing key", ErrOCRMissingKey, CodeOCRAuth},
		{"engine unavailable", ErrOCRUnavailable, CodeOCRUnavailable},
		{"rate limited", ErrOCRRateLimited, CodeOCRRateLimited},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := &recordingProvider{err: tc.err}
			_, err := Convert(context.Background(), bytes.NewReader(imageInputs(t)[0].data), Options{OCR: OCROptions{Mode: OCRAuto, Provider: provider}})
			if got := ErrorCodeOf(err); got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("err = %v (code %q), want code %q wrapping the sentinel", err, got, tc.want)
			}
		})
	}
}

func TestConvertImageWithoutProviderOrKeyIsOCRAuth(t *testing.T) {
	t.Setenv("MISTRAL_API_KEY", "")
	_, err := Convert(context.Background(), bytes.NewReader(imageInputs(t)[0].data), Options{OCR: OCROptions{Mode: OCRAuto}})
	if got := ErrorCodeOf(err); got != CodeOCRAuth {
		t.Errorf("err = %v (code %q), want ocrAuth", err, got)
	}
}

func TestConvertBadImagesFailWithStableCodes(t *testing.T) {
	good := imageInputs(t)[0].data
	multiPage := []byte("II*\x00\x08\x00\x00\x00\x00\x00\x08\x00\x00\x00")
	cases := []struct {
		name  string
		data  []byte
		want  ErrorCode
		fatal bool
	}{
		{"truncated png", good[:len(good)/2], CodeMalformed, false},
		{"oversized png", oversizedPNGHeader(t), CodeResourceLimit, true},
		{"multi-page tiff", multiPage, CodeUnsupported, false},
		{"gif", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"), CodeUnsupported, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := markdownProvider("never")
			_, err := Convert(context.Background(), bytes.NewReader(tc.data), Options{OCR: OCROptions{Mode: OCRAuto, Provider: provider}})
			if got := ErrorCodeOf(err); got != tc.want || IsFatal(err) != tc.fatal {
				t.Errorf("err = %v (code %q, fatal %v), want %q fatal %v", err, got, IsFatal(err), tc.want, tc.fatal)
			}
			if len(provider.calls) != 0 {
				t.Error("a rejected image reached the provider")
			}
		})
	}
}

// oversizedPNGHeader is a valid 1x1 PNG whose header claims 10000x10000.
func oversizedPNGHeader(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	ihdr := data[8:33]
	copy(ihdr[8:16], []byte{0, 0, 0x27, 0x10, 0, 0, 0x27, 0x10})
	crc := crc32.ChecksumIEEE(ihdr[4:21])
	copy(ihdr[21:25], []byte{byte(crc >> 24), byte(crc >> 16), byte(crc >> 8), byte(crc)})
	return data
}
