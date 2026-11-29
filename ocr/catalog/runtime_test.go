package catalog

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeArchive(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func wheel(t *testing.T, members map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if _, err := zw.Create("onnxruntime/capi/"); err != nil {
		t.Fatal(err)
	}
	for name, content := range members {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tgz(t *testing.T, members map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range members {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func assertExtracted(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(want) {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("extracted %v, want only %d wanted members", names, len(want))
	}
	for base, content := range want {
		got, err := os.ReadFile(filepath.Join(dir, base))
		if err != nil || string(got) != content {
			t.Errorf("%s = %q (%v), want %q", base, got, err, content)
		}
	}
}

func TestExtractWheelMembers(t *testing.T) {
	archive := writeArchive(t, "archive", wheel(t, map[string]string{
		"onnxruntime/capi/libonnxruntime.so.1.30.0":      "library",
		"onnxruntime/LICENSE":                            "licence",
		"onnxruntime/capi/onnxruntime_pybind11_state.so": "python binding",
		"onnxruntime-1.30.0.dist-info/METADATA":          "metadata",
	}))
	dir := t.TempDir()
	want := map[string]bool{"onnxruntime/capi/libonnxruntime.so.1.30.0": true, "onnxruntime/LICENSE": true}
	if err := extract(archive, dir, want); err != nil {
		t.Fatalf("extract: %v", err)
	}
	assertExtracted(t, dir, map[string]string{"libonnxruntime.so.1.30.0": "library", "LICENSE": "licence"})
}

func TestExtractTgzMembers(t *testing.T) {
	archive := writeArchive(t, "archive", tgz(t, map[string]string{
		"onnxruntime-linux-x64-1.30.0/lib/libonnxruntime.so.1.30.0": "library",
		"onnxruntime-linux-x64-1.30.0/include/onnxruntime_c_api.h":  "header",
	}))
	dir := t.TempDir()
	if err := extract(archive, dir, map[string]bool{"onnxruntime-linux-x64-1.30.0/lib/libonnxruntime.so.1.30.0": true}); err != nil {
		t.Fatalf("extract: %v", err)
	}
	assertExtracted(t, dir, map[string]string{"libonnxruntime.so.1.30.0": "library"})
}

func TestExtractWheelWithoutTheLibraryFails(t *testing.T) {
	archive := writeArchive(t, "archive", wheel(t, map[string]string{"onnxruntime/LICENSE": "licence"}))
	err := extract(archive, t.TempDir(), map[string]bool{"onnxruntime/capi/libonnxruntime.so.1.30.0": true, "onnxruntime/LICENSE": true})
	if err == nil || !strings.Contains(err.Error(), "libonnxruntime.so.1.30.0") {
		t.Fatalf("err = %v, want the missing library named", err)
	}
}

func TestExtractRejectsUnknownArchive(t *testing.T) {
	archive := writeArchive(t, "archive", []byte("not an archive"))
	if err := extract(archive, t.TempDir(), map[string]bool{"x": true}); err == nil {
		t.Fatal("extract accepted bytes that are neither zip nor gzip")
	}
}
