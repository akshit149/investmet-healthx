package core

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"

	"golang.org/x/crypto/curve25519"
)

// GenerateWireGuardPrivateKey creates a new base64-encoded WireGuard private key.
func GenerateWireGuardPrivateKey() (string, error) {
	var privateKey [32]byte
	if _, err := rand.Read(privateKey[:]); err != nil {
		return "", fmt.Errorf("generating private key: %w", err)
	}

	// Apply WireGuard private key clamp.
	privateKey[0] &= 248
	privateKey[31] = (privateKey[31] & 127) | 64

	return base64.StdEncoding.EncodeToString(privateKey[:]), nil
}

// GenerateWireGuardKeyPair creates an ephemeral base64-encoded WireGuard key pair.
func GenerateWireGuardKeyPair() (priv string, pub string, err error) {
	priv, err = GenerateWireGuardPrivateKey()
	if err != nil {
		return "", "", err
	}

	pub, err = GetPublicKey(priv)
	if err != nil {
		return "", "", fmt.Errorf("deriving public key: %w", err)
	}

	return priv, pub, nil
}

// GetPublicKey derives the base64-encoded WireGuard public key from a base64-encoded private key.
func GetPublicKey(privateKeyB64 string) (string, error) {
	privateKey, err := base64.StdEncoding.DecodeString(privateKeyB64)
	if err != nil {
		return "", fmt.Errorf("decoding private key: %w", err)
	}
	if len(privateKey) != 32 {
		return "", fmt.Errorf("invalid private key length: expected 32, got %d", len(privateKey))
	}

	var privateKeyArr [32]byte
	copy(privateKeyArr[:], privateKey)

	var publicKey [32]byte
	curve25519.ScalarBaseMult(&publicKey, &privateKeyArr)

	return base64.StdEncoding.EncodeToString(publicKey[:]), nil
}
