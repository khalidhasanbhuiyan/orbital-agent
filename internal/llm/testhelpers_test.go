package llm

import (
	"archive/zip"
	"io"
	"time"
)

func dataTime() time.Time { return time.Unix(1700000000, 0) }
func sleepMS(n int)       { time.Sleep(time.Duration(n) * time.Millisecond) }
func newZipWriter(w io.Writer) *zip.Writer {
	return zip.NewWriter(w)
}
func zwAdd(zw *zip.Writer, name, body string) error {
	f, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = f.Write([]byte(body))
	return err
}
