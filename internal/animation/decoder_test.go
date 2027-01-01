package animation

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"testing"
)

func TestDecryptUsesDivoomCBCIV(t *testing.T) {
	plaintext := bytes.Repeat([]byte{0x5a}, aes.BlockSize)
	block, err := aes.NewCipher([]byte(artworkAESKey))
	if err != nil {
		t.Fatal(err)
	}
	encrypted := make([]byte, aes.BlockSize)
	cipher.NewCBCEncrypter(block, []byte(artworkAESIV)).CryptBlocks(encrypted, plaintext)

	got, err := decrypt(encrypted)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("decrypted bytes = %x, want %x", got, plaintext)
	}
}

func TestDecryptRejectsInvalidPayloadLength(t *testing.T) {
	if _, err := decrypt(make([]byte, aes.BlockSize-1)); err == nil {
		t.Fatal("decrypt accepted an AES-block-misaligned payload")
	}
}
