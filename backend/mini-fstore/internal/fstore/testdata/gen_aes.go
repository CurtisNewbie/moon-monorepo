// Writes testdata/aes256.zip, the AES-256 fixture the entry-reader tests use.
// Info-ZIP cannot write AES, so yeka/zip's writer produces it; run it from the
// module root:
//
//	go run ./internal/fstore/testdata/gen_aes.go
package main

import (
	"bytes"
	"fmt"
	"os"

	"github.com/yeka/zip"
)

const (
	output   = "internal/fstore/testdata/aes256.zip"
	password = "op3n-sesame"
)

type entry struct {
	name   string
	method uint16
	body   []byte
}

func main() {
	entries := []entry{
		{name: "docs/secret.txt", method: zip.Deflate, body: []byte("the AES entry's bytes")},
		{name: "docs/aes-large.bin", method: zip.Deflate, body: bytes.Repeat([]byte("aes-256 content "), 512)},
		{name: "docs/aes-stored.bin", method: zip.Store, body: bytes.Repeat([]byte("stored aes-256 content "), 512)},
	}

	f, err := os.Create(output)
	if err != nil {
		fail(err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: e.method}
		h.SetPassword(password)
		h.SetEncryptionMethod(zip.AES256Encryption)
		w, err := zw.CreateHeader(h)
		if err != nil {
			fail(err)
		}
		if _, err := w.Write(e.body); err != nil {
			fail(err)
		}
	}
	if err := zw.Close(); err != nil {
		fail(err)
	}
	if err := f.Close(); err != nil {
		fail(err)
	}
	fmt.Println("wrote", output)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
