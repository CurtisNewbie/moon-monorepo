package fstore

import (
	"encoding/binary"
	"errors"
	"hash"
	"hash/crc32"
	"io"

	"github.com/curtisnewbie/mini-fstore/api"
	"github.com/curtisnewbie/miso/errs"
	"github.com/yeka/zip"
)

// zipCryptoHeaderLen is the length of the ZipCrypto encryption header: the 12
// bytes of ciphertext that precede an encrypted entry's data.
const zipCryptoHeaderLen = 12

// winzipAESExtraID marks the WinZip AES extra field, which tells an AES entry
// apart from a ZipCrypto one.
const winzipAESExtraID = 0x9901

// zipDataDescriptorFlag is the general-purpose bit an entry sets when its
// sizes and CRC follow the data instead of sitting in its local header. Such an
// entry's ZipCrypto header carries the DOS time's high byte, not the CRC's.
const zipDataDescriptorFlag = 0x8

// zipEntryEncryption is how a stored entry's data is protected.
type zipEntryEncryption int

const (
	zipEntryPlain zipEntryEncryption = iota
	zipEntryZipCrypto
	zipEntryAES
)

// zipEntryEncryptionOf reads the entry's encryption flag and looks for the
// WinZip AES extra field: an encrypted entry without it is ZipCrypto.
func zipEntryEncryptionOf(entry *zip.File) zipEntryEncryption {
	if !entry.IsEncrypted() {
		return zipEntryPlain
	}
	if hasWinZipAESExtra(entry.Extra) {
		return zipEntryAES
	}
	return zipEntryZipCrypto
}

// hasWinZipAESExtra walks the entry's extra fields looking for the AES one.
func hasWinZipAESExtra(extra []byte) bool {
	for len(extra) >= 4 {
		id := binary.LittleEndian.Uint16(extra[0:2])
		size := int(binary.LittleEndian.Uint16(extra[2:4]))
		if id == winzipAESExtraID {
			return true
		}
		if 4+size > len(extra) {
			return false
		}
		extra = extra[4+size:]
	}
	return false
}

// zipCryptoCheckByte returns the byte the decrypted ZipCrypto header must end
// with: the CRC's high byte, or the DOS time's high byte when the entry uses a
// data descriptor. It is the only cheap proof that a password opens an entry.
func zipCryptoCheckByte(entry *zip.File) byte {
	if entry.Flags&zipDataDescriptorFlag != 0 {
		return byte(entry.ModifiedTime >> 8)
	}
	return byte(entry.CRC32 >> 8)
}

// zipCryptoCipher is ZipCrypto's keystream: three keys seeded from the password
// and advanced by every plaintext byte, so the cipher state depends on the whole
// prefix already decrypted.
type zipCryptoCipher struct {
	keys [3]uint32
}

func newZipCryptoCipher(password string) zipCryptoCipher {
	c := zipCryptoCipher{keys: [3]uint32{0x12345678, 0x23456789, 0x34567890}}
	for i := 0; i < len(password); i++ {
		c.updateKeys(password[i])
	}
	return c
}

func (c *zipCryptoCipher) updateKeys(b byte) {
	c.keys[0] = crc32.IEEETable[byte(c.keys[0])^b] ^ (c.keys[0] >> 8)
	c.keys[1] += c.keys[0] & 0xff
	c.keys[1] = c.keys[1]*134775813 + 1
	c.keys[2] = crc32.IEEETable[byte(c.keys[2])^byte(c.keys[1]>>24)] ^ (c.keys[2] >> 8)
}

func (c *zipCryptoCipher) magicByte() byte {
	t := c.keys[2] | 2
	return byte((t * (t ^ 1)) >> 8)
}

// decrypt decrypts p in place.
func (c *zipCryptoCipher) decrypt(p []byte) {
	for i, v := range p {
		plain := v ^ c.magicByte()
		c.updateKeys(plain)
		p[i] = plain
	}
}

// zipCryptoReader decrypts the entry's body as it is read, so a download never
// holds more than the read buffer.
type zipCryptoReader struct {
	src    io.Reader
	cipher zipCryptoCipher
}

func (z *zipCryptoReader) Read(p []byte) (int, error) {
	n, err := z.src.Read(p)
	z.cipher.decrypt(p[:n])
	return n, err
}

// newZipCryptoBody decrypts the entry's 12-byte header and compares its check
// byte, then returns the rest of the ciphertext as a streaming decryptor. A
// mismatched check byte means the password does not open the entry, and the
// body is never touched.
func newZipCryptoBody(ciphertext io.Reader, password string, check byte) (io.Reader, error) {
	cipher := newZipCryptoCipher(password)

	var hdr [zipCryptoHeaderLen]byte
	if _, err := io.ReadFull(ciphertext, hdr[:]); err != nil {
		return nil, errs.NewErrfCode(api.IllegalFormat, "Zip entry cannot be read").
			WithInternalMsg("failed to read the zipcrypto header, %v", err)
	}
	cipher.decrypt(hdr[:])
	if hdr[zipCryptoHeaderLen-1] != check {
		return nil, api.ErrZipEntryBadPassword.New()
	}
	return &zipCryptoReader{src: ciphertext, cipher: cipher}, nil
}

// zipCRCCheck verifies the entry's CRC-32 once the stream ends, so a stream that
// decrypted to the wrong bytes ends with an error instead of a saved file.
type zipCRCCheck struct {
	r    io.Reader
	sum  hash.Hash32
	want uint32
}

func (z *zipCRCCheck) Read(p []byte) (int, error) {
	n, err := z.r.Read(p)
	if n > 0 {
		z.sum.Write(p[:n])
	}
	// an archive that wrote no CRC cannot be checked, as in archive/zip
	if errors.Is(err, io.EOF) && z.want != 0 && z.sum.Sum32() != z.want {
		return n, zip.ErrChecksum
	}
	return n, err
}
