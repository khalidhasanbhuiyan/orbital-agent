package uploads

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func TestAnyTypeArchiveDelete(t *testing.T) {
	s := New(t.TempDir())
	m, e := s.Save("note.txt", strings.NewReader("hello orbital"))
	if e != nil || m.Kind != "text" || !strings.Contains(m.Preview, "hello") {
		t.Fatal(m, e)
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, _ := z.Create("../evil.txt")
	w.Write([]byte("x"))
	z.Close()
	a, e := s.Save("a.zip", &buf)
	if e != nil || len(a.Archive) != 1 {
		t.Fatal(a, e)
	}
	b, e := s.Save("x.bin", bytes.NewReader([]byte{0, 1, 2}))
	if e != nil || b.Kind != "file" {
		t.Fatal(b, e)
	}
	if !s.Delete(m.ID) {
		t.Fatal("delete")
	}
	if _, ok := s.Get(m.ID); ok {
		t.Fatal("still")
	}
}
