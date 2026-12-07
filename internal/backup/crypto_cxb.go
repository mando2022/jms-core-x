package backup

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	cxbMagic   = "CXB1"
	cxbVersion = uint16(2) // v2 = chunked streaming AEAD

	saltLen      = 16
	nonceBaseLen = 8 // nonce = nonceBase(8) || counter(4)
	nonceLen     = 12

	pbkdf2Iters = 200_000
	keyLen      = 32 // AES-256

	defaultChunkSize = 1 << 20 // 1MB
)

var (
	ErrMissingPassphrase   = errors.New("missing passphrase")
	ErrInvalidBackupFormat = errors.New("invalid backup format")
	ErrDecryptFailed       = errors.New("decrypt failed")
)

var appStaticSecret = []byte("COREX::JMS::BACKUP::v1")

func EncryptCxb(plaintext []byte, passphrase string) ([]byte, error) {
	var buf bytes.Buffer
	if err := EncryptCxbFromReader(&buf, bytes.NewReader(plaintext), int64(len(plaintext)), passphrase, defaultChunkSize); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func DecryptCxb(container []byte, passphrase string) ([]byte, error) {
	var out bytes.Buffer
	if err := DecryptCxbToWriter(bytes.NewReader(container), int64(len(container)), &out, passphrase); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// magic[4] | version[2] | salt[16] | nonceBase[8] | chunkSize[4] | repeat {ctLen[4] | ctBytes[ctLen]}
func EncryptCxbFromReader(w io.Writer, r io.Reader, _plaintextSize int64, passphrase string, chunkSize int) error {
	if passphrase == "" {
		return ErrMissingPassphrase
	}
	if chunkSize <= 0 {
		chunkSize = defaultChunkSize
	}

	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return err
	}
	nonceBase := make([]byte, nonceBaseLen)
	if _, err := io.ReadFull(rand.Reader, nonceBase); err != nil {
		return err
	}

	key := deriveKey(passphrase, salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	bw := bufio.NewWriterSize(w, 256*1024)
	defer bw.Flush()

	if _, err := bw.WriteString(cxbMagic); err != nil {
		return err
	}
	if err := binary.Write(bw, binary.BigEndian, cxbVersion); err != nil {
		return err
	}
	if _, err := bw.Write(salt); err != nil {
		return err
	}
	if _, err := bw.Write(nonceBase); err != nil {
		return err
	}
	if err := binary.Write(bw, binary.BigEndian, uint32(chunkSize)); err != nil {
		return err
	}

	aad := buildAADv2(salt, nonceBase, uint32(chunkSize))

	buf := make([]byte, chunkSize)
	var counter uint32 = 0

	for {
		n, err := r.Read(buf)
		if n > 0 {
			nonce := make([]byte, 0, nonceLen)
			nonce = append(nonce, nonceBase...)
			cn := make([]byte, 4)
			binary.BigEndian.PutUint32(cn, counter)
			nonce = append(nonce, cn...)

			ct := gcm.Seal(nil, nonce, buf[:n], aad)

			if err := binary.Write(bw, binary.BigEndian, uint32(len(ct))); err != nil {
				return err
			}
			if _, err := bw.Write(ct); err != nil {
				return err
			}
			counter++
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}

	if err := binary.Write(bw, binary.BigEndian, uint32(0)); err != nil {
		return err
	}
	return nil
}

func DecryptCxbToWriter(rAt io.ReaderAt, size int64, w io.Writer, passphrase string) error {
	if passphrase == "" {
		return ErrMissingPassphrase
	}
	if rAt == nil || size < 4+2+saltLen+nonceBaseLen+4 {
		return ErrInvalidBackupFormat
	}

	hdr := make([]byte, 4+2+saltLen+nonceBaseLen+4)
	if _, err := rAt.ReadAt(hdr, 0); err != nil {
		return err
	}
	if string(hdr[:4]) != cxbMagic {
		return ErrInvalidBackupFormat
	}
	ver := binary.BigEndian.Uint16(hdr[4:6])
	if ver != cxbVersion {
		return fmt.Errorf("unsupported cxb version: %d", ver)
	}

	off := 6
	salt := hdr[off : off+saltLen]
	off += saltLen
	nonceBase := hdr[off : off+nonceBaseLen]
	off += nonceBaseLen
	chunkSize := binary.BigEndian.Uint32(hdr[off : off+4])

	key := deriveKey(passphrase, salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	aad := buildAADv2(salt, nonceBase, chunkSize)

	var counter uint32 = 0
	pos := int64(len(hdr))

	for {
		if pos+4 > size {
			return ErrInvalidBackupFormat
		}
		lenBuf := make([]byte, 4)
		if _, err := rAt.ReadAt(lenBuf, pos); err != nil {
			return err
		}
		pos += 4
		ctLen := binary.BigEndian.Uint32(lenBuf)
		if ctLen == 0 {
			break
		}
		if pos+int64(ctLen) > size {
			return ErrInvalidBackupFormat
		}
		ct := make([]byte, ctLen)
		if _, err := rAt.ReadAt(ct, pos); err != nil {
			return err
		}
		pos += int64(ctLen)

		nonce := make([]byte, 0, nonceLen)
		nonce = append(nonce, nonceBase...)
		cn := make([]byte, 4)
		binary.BigEndian.PutUint32(cn, counter)
		nonce = append(nonce, cn...)

		plain, err := gcm.Open(nil, nonce, ct, aad)
		if err != nil {
			return ErrDecryptFailed
		}
		if _, err := w.Write(plain); err != nil {
			return err
		}
		counter++
	}
	return nil
}

func buildAADv2(salt, nonceBase []byte, chunkSize uint32) []byte {
	aad := make([]byte, 0, 4+2+saltLen+nonceBaseLen+4)
	aad = append(aad, []byte(cxbMagic)...)
	v := make([]byte, 2)
	binary.BigEndian.PutUint16(v, cxbVersion)
	aad = append(aad, v...)
	aad = append(aad, salt...)
	aad = append(aad, nonceBase...)
	cs := make([]byte, 4)
	binary.BigEndian.PutUint32(cs, chunkSize)
	aad = append(aad, cs...)
	return aad
}

func deriveKey(passphrase string, salt []byte) []byte {
	ikm := append(append([]byte{}, appStaticSecret...), []byte("::")...)
	ikm = append(ikm, []byte(passphrase)...)
	return pbkdf2SHA256(ikm, salt, pbkdf2Iters, keyLen)
}

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	hLen := 32
	numBlocks := (keyLen + hLen - 1) / hLen
	var dk []byte
	for block := 1; block <= numBlocks; block++ {
		t := pbkdf2F(password, salt, iter, uint32(block))
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func pbkdf2F(password, salt []byte, iter int, blockIndex uint32) []byte {
	b := make([]byte, len(salt)+4)
	copy(b, salt)
	binary.BigEndian.PutUint32(b[len(salt):], blockIndex)

	u := hmacSHA256(password, b)
	out := make([]byte, len(u))
	copy(out, u)

	for i := 1; i < iter; i++ {
		u = hmacSHA256(password, u)
		for j := range out {
			out[j] ^= u[j]
		}
	}
	return out
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}
