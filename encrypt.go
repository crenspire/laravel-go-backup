package backup

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// The encrypted file format, shared with the Rust crate crenspire-backup:
//
//	header  = "CRBACKUP" | version (1 byte, 1) | chunk size (uint32, big
//	          endian) | nonce prefix (7 random bytes)           = 20 bytes
//	chunk i = AES-256-GCM(plaintext chunk i), 16-byte tag appended
//
// Every chunk but the last holds exactly chunk size bytes of plaintext; the
// last holds from 0 to chunk size bytes. The nonce of chunk i is the nonce
// prefix, i as a big-endian uint32, and 1 for the last chunk or 0 for the
// others, and the header is each chunk's additional data. A file that is
// truncated, reordered, or extended fails to decrypt.
const (
	magic           = "CRBACKUP"
	formatVersion   = 1
	headerSize      = len(magic) + 1 + 4 + noncePrefixSize
	noncePrefixSize = 7
	tagSize         = 16
	// ChunkSize is the plaintext size of each encrypted chunk.
	ChunkSize = 64 * 1024
)

// EncryptedExtension ends the name of an encrypted backup.
const EncryptedExtension = ".enc"

// ErrDecrypt reports a file that isn't an encrypted backup, was encrypted
// with another key, or was changed after it was encrypted.
var ErrDecrypt = errors.New("backup: the file can't be decrypted: it isn't an encrypted backup, the key is wrong, or the file was changed")

// ParseKey decodes an encryption key: 32 bytes as they are, or
// base64:<the base64 of 32 bytes>. Generate one with
// openssl rand -base64 32 and prefix it with base64:.
func ParseKey(value string) ([]byte, error) {
	if encoded, ok := strings.CutPrefix(value, "base64:"); ok {
		key, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, errors.New("isn't valid base64 after base64:")
		}
		if len(key) != 32 {
			return nil, fmt.Errorf("decodes to %d bytes, but AES-256 needs 32", len(key))
		}

		return key, nil
	}
	if len(value) != 32 {
		return nil, fmt.Errorf("is %d bytes, but AES-256 needs 32: set it to 32 characters, or to base64: and the base64 of 32 random bytes", len(value))
	}

	return []byte(value), nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	return cipher.NewGCM(block)
}

func chunkNonce(prefix []byte, counter uint32, last bool) []byte {
	nonce := make([]byte, 12)
	copy(nonce, prefix)
	binary.BigEndian.PutUint32(nonce[noncePrefixSize:], counter)
	if last {
		nonce[11] = 1
	}

	return nonce
}

// encryptWriter encrypts what is written to it into w.
type encryptWriter struct {
	w       io.Writer
	aead    cipher.AEAD
	header  []byte
	buf     []byte
	counter uint32
	closed  bool
}

// NewEncryptWriter returns a writer that encrypts what is written to it with
// the 32-byte key into w. Close it to write the last chunk; Close doesn't
// close w.
func NewEncryptWriter(w io.Writer, key []byte) (io.WriteCloser, error) {
	aead, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	header := make([]byte, 0, headerSize)
	header = append(header, magic...)
	header = append(header, formatVersion)
	header = binary.BigEndian.AppendUint32(header, ChunkSize)
	prefix := make([]byte, noncePrefixSize)
	if _, err := rand.Read(prefix); err != nil {
		return nil, err
	}
	header = append(header, prefix...)
	if _, err := w.Write(header); err != nil {
		return nil, err
	}

	return &encryptWriter{w: w, aead: aead, header: header, buf: make([]byte, 0, 2*ChunkSize)}, nil
}

func (e *encryptWriter) Write(p []byte) (int, error) {
	if e.closed {
		return 0, errors.New("backup: write to a closed encrypt writer")
	}
	e.buf = append(e.buf, p...)
	// Hold back a full chunk: only Close knows which chunk is the last.
	for len(e.buf) > ChunkSize {
		if err := e.seal(e.buf[:ChunkSize], false); err != nil {
			return 0, err
		}
		e.buf = append(e.buf[:0], e.buf[ChunkSize:]...)
	}

	return len(p), nil
}

func (e *encryptWriter) seal(chunk []byte, last bool) error {
	if e.counter == ^uint32(0) {
		return errors.New("backup: the file is too large to encrypt")
	}
	sealed := e.aead.Seal(nil, chunkNonce(e.header[headerSize-noncePrefixSize:], e.counter, last), chunk, e.header)
	e.counter++
	_, err := e.w.Write(sealed)

	return err
}

// Close writes the last chunk.
func (e *encryptWriter) Close() error {
	if e.closed {
		return nil
	}
	e.closed = true

	return e.seal(e.buf, true)
}

// Decrypt decrypts an encrypted backup from src into dst with the 32-byte
// key. It returns [ErrDecrypt] for a file it can't decrypt, and dst may
// then hold the chunks before the bad one.
func Decrypt(dst io.Writer, src io.Reader, key []byte) error {
	aead, err := newGCM(key)
	if err != nil {
		return err
	}
	header := make([]byte, headerSize)
	if _, err := io.ReadFull(src, header); err != nil {
		return ErrDecrypt
	}
	if !bytes.Equal(header[:len(magic)], []byte(magic)) || header[len(magic)] != formatVersion {
		return ErrDecrypt
	}
	size := binary.BigEndian.Uint32(header[len(magic)+1:])
	if size == 0 || size > 64<<20 {
		return ErrDecrypt
	}
	prefix := header[headerSize-noncePrefixSize:]

	in := bufio.NewReaderSize(src, int(size)+tagSize+1)
	chunk := make([]byte, int(size)+tagSize)
	for counter := uint32(0); ; counter++ {
		n, err := io.ReadFull(in, chunk)
		last := false
		switch {
		case errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF):
			last = true
		case err != nil:
			return err
		default:
			if _, err := in.Peek(1); errors.Is(err, io.EOF) {
				last = true
			} else if err != nil {
				return err
			}
		}
		plain, err := aead.Open(chunk[:0], chunkNonce(prefix, counter, last), chunk[:n], header)
		if err != nil {
			return ErrDecrypt
		}
		if _, err := dst.Write(plain); err != nil {
			return err
		}
		if last {
			return nil
		}
	}
}
