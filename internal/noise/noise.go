// Package noise implements Noise_XX_25519_AESGCM_SHA256 with the Go standard
// library. It contains both roles so the protocol can be tested end-to-end
// without the live Muse gateway.
package noise

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// Protocol is the exact Noise protocol name used by the Hatch gateway.
const Protocol = "Noise_XX_25519_AESGCM_SHA256"

const (
	HashLen = 32
	KeyLen  = 32
	TagLen  = 16
)

const (
	nonceLen    = 12
	encKeyLen   = KeyLen + TagLen // an encrypted static key
	msg1MinLen  = KeyLen
	msg2MinLen  = KeyLen + encKeyLen + TagLen
	msg3MinLen  = encKeyLen + TagLen
	phaseFailed = -1
)

var (
	// ErrNonceExhausted protects against reusing an AEAD nonce.
	ErrNonceExhausted = errors.New("noise: cipher nonce exhausted")
	// ErrShortMessage is returned when a handshake message is truncated.
	ErrShortMessage = errors.New("noise: handshake message is too short")
)

// KeyPair is a raw 32-byte X25519 key pair.
type KeyPair struct {
	Priv [KeyLen]byte
	Pub  [KeyLen]byte
}

// GenerateKeyPair creates a fresh X25519 key pair.
func GenerateKeyPair() (KeyPair, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return KeyPair{}, fmt.Errorf("noise: generate X25519 key: %w", err)
	}
	var kp KeyPair
	copy(kp.Priv[:], priv.Bytes())
	copy(kp.Pub[:], priv.PublicKey().Bytes())
	return kp, nil
}

// DH performs a raw X25519 Diffie-Hellman operation.
func DH(priv, pub [KeyLen]byte) ([KeyLen]byte, error) {
	var out [KeyLen]byte
	p, err := ecdh.X25519().NewPrivateKey(priv[:])
	if err != nil {
		return out, fmt.Errorf("noise: invalid private key: %w", err)
	}
	q, err := ecdh.X25519().NewPublicKey(pub[:])
	if err != nil {
		return out, fmt.Errorf("noise: invalid public key: %w", err)
	}
	secret, err := p.ECDH(q)
	if err != nil {
		return out, fmt.Errorf("noise: X25519 exchange: %w", err)
	}
	copy(out[:], secret)
	return out, nil
}

// HKDF derives the new chaining key and cipher key from ck and ikm: HKDF-SHA256
// with ck as the salt and empty info, expanded to 64 bytes.
func HKDF(ck, ikm []byte) ([KeyLen]byte, [KeyLen]byte, error) {
	var first, second [KeyLen]byte
	okm, err := hkdf.Key(sha256.New, ikm, ck, "", 2*KeyLen)
	if err != nil {
		return first, second, fmt.Errorf("noise: HKDF: %w", err)
	}
	copy(first[:], okm[:KeyLen])
	copy(second[:], okm[KeyLen:])
	return first, second, nil
}

// NoiseNonce builds the 96-bit AES-GCM nonce: four zero bytes followed by the
// 64-bit big-endian counter.
func NoiseNonce(n uint64) [nonceLen]byte {
	var out [nonceLen]byte
	binary.BigEndian.PutUint64(out[4:], n)
	return out
}

// CipherState is an AEAD cipher with a monotonically increasing nonce.
type CipherState struct {
	aead     cipher.AEAD
	nonce    uint64
	nonceBuf [nonceLen]byte
}

// NewCipherState creates an AES-256-GCM cipher state for key.
func NewCipherState(key [KeyLen]byte) (*CipherState, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("noise: AES cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("noise: AES-GCM: %w", err)
	}
	return &CipherState{aead: aead}, nil
}

// Encrypt seals plaintext with ad as associated data.
func (c *CipherState) Encrypt(ad, plaintext []byte) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, errors.New("noise: cipher has no key")
	}
	if c.nonce == math.MaxUint64 {
		return nil, ErrNonceExhausted
	}
	c.nonceBuf = NoiseNonce(c.nonce)
	out := c.aead.Seal(nil, c.nonceBuf[:], plaintext, ad)
	c.nonce++
	return out, nil
}

// Decrypt opens ciphertext with ad as associated data.
func (c *CipherState) Decrypt(ad, ciphertext []byte) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, errors.New("noise: cipher has no key")
	}
	if len(ciphertext) < TagLen {
		return nil, errors.New("noise: ciphertext is shorter than the AEAD tag")
	}
	if c.nonce == math.MaxUint64 {
		return nil, ErrNonceExhausted
	}
	c.nonceBuf = NoiseNonce(c.nonce)
	out, err := c.aead.Open(nil, c.nonceBuf[:], ciphertext, ad)
	if err != nil {
		return nil, fmt.Errorf("noise: AEAD authentication failed: %w", err)
	}
	c.nonce++
	return out, nil
}

// SymmetricState tracks the Noise handshake hash and chaining key.
type SymmetricState struct {
	h  [HashLen]byte
	ck [HashLen]byte
	cs *CipherState
}

// NewSymmetricState initialises the handshake state for a protocol name.
func NewSymmetricState(protocol string) *SymmetricState {
	var h [HashLen]byte
	if len(protocol) <= HashLen {
		copy(h[:], protocol)
	} else {
		h = sha256.Sum256([]byte(protocol))
	}
	return &SymmetricState{h: h, ck: h}
}

// MixHash mixes data into the handshake hash.
func (s *SymmetricState) MixHash(data []byte) {
	h := sha256.New()
	h.Write(s.h[:])
	h.Write(data)
	h.Sum(s.h[:0])
}

// MixKey derives a new chaining key and cipher key.
func (s *SymmetricState) MixKey(ikm []byte) error {
	ck, key, err := HKDF(s.ck[:], ikm)
	if err != nil {
		return err
	}
	s.ck = ck
	cs, err := NewCipherState(key)
	if err != nil {
		return err
	}
	s.cs = cs
	return nil
}

// EncryptAndHash encrypts plaintext with the handshake hash as associated data
// and mixes the resulting ciphertext into the handshake hash.
func (s *SymmetricState) EncryptAndHash(plaintext []byte) ([]byte, error) {
	var ciphertext []byte
	var err error
	if s.cs != nil {
		ciphertext, err = s.cs.Encrypt(s.h[:], plaintext)
		if err != nil {
			return nil, err
		}
	} else {
		ciphertext = append([]byte(nil), plaintext...)
	}
	s.MixHash(ciphertext)
	return ciphertext, nil
}

// DecryptAndHash decrypts ciphertext and mixes it into the handshake hash.
func (s *SymmetricState) DecryptAndHash(ciphertext []byte) ([]byte, error) {
	var plaintext []byte
	var err error
	if s.cs != nil {
		plaintext, err = s.cs.Decrypt(s.h[:], ciphertext)
		if err != nil {
			return nil, err
		}
	} else {
		plaintext = append([]byte(nil), ciphertext...)
	}
	s.MixHash(ciphertext)
	return plaintext, nil
}

// Split derives the two transport cipher states from the chaining key.
func (s *SymmetricState) Split() (*CipherState, *CipherState, error) {
	first, second, err := HKDF(s.ck[:], nil)
	if err != nil {
		return nil, nil, err
	}
	c1, err := NewCipherState(first)
	if err != nil {
		return nil, nil, err
	}
	c2, err := NewCipherState(second)
	if err != nil {
		return nil, nil, err
	}
	return c1, c2, nil
}

// HandshakeResult is the transport state produced by the final XX message.
type HandshakeResult struct {
	Send          *CipherState
	Recv          *CipherState
	RemoteStatic  [KeyLen]byte
	HandshakeHash [HashLen]byte
	Payload       []byte
}

// handshake is the state shared by both XX roles.
type handshake struct {
	ss    *SymmetricState
	s     KeyPair
	e     KeyPair
	re    [KeyLen]byte
	rs    [KeyLen]byte
	phase int
}

// Initiator is the XX initiator. The CLI uses this role.
type Initiator struct{ handshake }

// NewInitiator creates an XX initiator with a fresh static key.
func NewInitiator() (*Initiator, error) {
	static, err := GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	return NewInitiatorWithStatic(static, nil)
}

// NewInitiatorWithStatic creates an initiator with a caller-supplied static key.
func NewInitiatorWithStatic(static KeyPair, prologue []byte) (*Initiator, error) {
	ss := NewSymmetricState(Protocol)
	ss.MixHash(prologue)
	return &Initiator{handshake{ss: ss, s: static, phase: 1}}, nil
}

// WriteMessage1 creates the first XX handshake message.
func (i *Initiator) WriteMessage1(payload []byte) ([]byte, error) {
	if i.phase != 1 {
		return nil, errors.New("noise: WriteMessage1 in the wrong phase")
	}
	e, err := GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	i.e = e
	i.ss.MixHash(i.e.Pub[:])
	encrypted, err := i.ss.EncryptAndHash(payload)
	if err != nil {
		return nil, err
	}
	i.phase = 2
	out := make([]byte, 0, KeyLen+len(encrypted))
	out = append(out, i.e.Pub[:]...)
	out = append(out, encrypted...)
	return out, nil
}

// ReadMessage2 consumes the responder's second XX message.
//
// A failure after the length check poisons the handshake: the state is half
// mutated, so a retry would silently use a diverged transcript.
func (i *Initiator) ReadMessage2(message []byte) (payload []byte, err error) {
	if i.phase != 2 {
		return nil, errors.New("noise: ReadMessage2 in the wrong phase")
	}
	if len(message) < msg2MinLen {
		return nil, fmt.Errorf("%w (message 2 has %d bytes)", ErrShortMessage, len(message))
	}
	defer func() {
		if err != nil {
			i.phase = phaseFailed
		}
	}()
	copy(i.re[:], message[:KeyLen])
	i.ss.MixHash(i.re[:])
	ee, err := DH(i.e.Priv, i.re)
	if err != nil {
		return nil, err
	}
	if err := i.ss.MixKey(ee[:]); err != nil {
		return nil, err
	}
	rs, err := i.ss.DecryptAndHash(message[KeyLen : KeyLen+encKeyLen])
	if err != nil {
		return nil, err
	}
	if len(rs) != KeyLen {
		return nil, errors.New("noise: responder static key is not 32 bytes")
	}
	copy(i.rs[:], rs)
	es, err := DH(i.e.Priv, i.rs)
	if err != nil {
		return nil, err
	}
	if err := i.ss.MixKey(es[:]); err != nil {
		return nil, err
	}
	payload, err = i.ss.DecryptAndHash(message[KeyLen+encKeyLen:])
	if err != nil {
		return nil, err
	}
	i.phase = 3
	return payload, nil
}

// WriteMessage3 creates the final XX message and the transport ciphers.
func (i *Initiator) WriteMessage3(payload []byte) ([]byte, *HandshakeResult, error) {
	if i.phase != 3 {
		return nil, nil, errors.New("noise: WriteMessage3 in the wrong phase")
	}
	encryptedStatic, err := i.ss.EncryptAndHash(i.s.Pub[:])
	if err != nil {
		return nil, nil, err
	}
	se, err := DH(i.s.Priv, i.re)
	if err != nil {
		return nil, nil, err
	}
	if err := i.ss.MixKey(se[:]); err != nil {
		return nil, nil, err
	}
	encryptedPayload, err := i.ss.EncryptAndHash(payload)
	if err != nil {
		return nil, nil, err
	}
	send, recv, err := i.ss.Split()
	if err != nil {
		return nil, nil, err
	}
	i.phase = 4
	out := make([]byte, 0, len(encryptedStatic)+len(encryptedPayload))
	out = append(out, encryptedStatic...)
	out = append(out, encryptedPayload...)
	return out, &HandshakeResult{Send: send, Recv: recv, RemoteStatic: i.rs, HandshakeHash: i.ss.h}, nil
}

// Responder is the XX responder. It exists for tests and local mocks.
type Responder struct{ handshake }

// NewResponder creates an XX responder with a fresh static key.
func NewResponder() (*Responder, error) {
	static, err := GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	return NewResponderWithStatic(static, nil)
}

// NewResponderWithStatic creates a responder with a caller-supplied static key.
func NewResponderWithStatic(static KeyPair, prologue []byte) (*Responder, error) {
	ss := NewSymmetricState(Protocol)
	ss.MixHash(prologue)
	return &Responder{handshake{ss: ss, s: static, phase: 1}}, nil
}

// ReadMessage1 consumes the initiator's first message.
//
// A failure after the length check poisons the handshake.
func (r *Responder) ReadMessage1(message []byte) ([]byte, error) {
	if r.phase != 1 {
		return nil, errors.New("noise: ReadMessage1 in the wrong phase")
	}
	if len(message) < msg1MinLen {
		return nil, fmt.Errorf("%w (message 1 has %d bytes)", ErrShortMessage, len(message))
	}
	copy(r.re[:], message[:KeyLen])
	r.ss.MixHash(r.re[:])
	payload, err := r.ss.DecryptAndHash(message[KeyLen:])
	if err != nil {
		r.phase = phaseFailed
		return nil, err
	}
	r.phase = 2
	return payload, nil
}

// WriteMessage2 creates the responder's second message.
func (r *Responder) WriteMessage2(payload []byte) ([]byte, error) {
	if r.phase != 2 {
		return nil, errors.New("noise: WriteMessage2 in the wrong phase")
	}
	e, err := GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	r.e = e
	r.ss.MixHash(r.e.Pub[:])
	ee, err := DH(r.e.Priv, r.re)
	if err != nil {
		return nil, err
	}
	if err := r.ss.MixKey(ee[:]); err != nil {
		return nil, err
	}
	encryptedStatic, err := r.ss.EncryptAndHash(r.s.Pub[:])
	if err != nil {
		return nil, err
	}
	es, err := DH(r.s.Priv, r.re)
	if err != nil {
		return nil, err
	}
	if err := r.ss.MixKey(es[:]); err != nil {
		return nil, err
	}
	encryptedPayload, err := r.ss.EncryptAndHash(payload)
	if err != nil {
		return nil, err
	}
	r.phase = 3
	out := make([]byte, 0, KeyLen+len(encryptedStatic)+len(encryptedPayload))
	out = append(out, r.e.Pub[:]...)
	out = append(out, encryptedStatic...)
	out = append(out, encryptedPayload...)
	return out, nil
}

// ReadMessage3 consumes the initiator's final message.
//
// A failure after the length check poisons the handshake.
func (r *Responder) ReadMessage3(message []byte) (result *HandshakeResult, err error) {
	if r.phase != 3 {
		return nil, errors.New("noise: ReadMessage3 in the wrong phase")
	}
	if len(message) < msg3MinLen {
		return nil, fmt.Errorf("%w (message 3 has %d bytes)", ErrShortMessage, len(message))
	}
	defer func() {
		if err != nil {
			r.phase = phaseFailed
		}
	}()
	rs, err := r.ss.DecryptAndHash(message[:encKeyLen])
	if err != nil {
		return nil, err
	}
	if len(rs) != KeyLen {
		return nil, errors.New("noise: initiator static key is not 32 bytes")
	}
	copy(r.rs[:], rs)
	se, err := DH(r.e.Priv, r.rs)
	if err != nil {
		return nil, err
	}
	if err := r.ss.MixKey(se[:]); err != nil {
		return nil, err
	}
	payload, err := r.ss.DecryptAndHash(message[encKeyLen:])
	if err != nil {
		return nil, err
	}
	first, second, err := r.ss.Split()
	if err != nil {
		return nil, err
	}
	r.phase = 4
	// The responder sends on the second key and receives on the first.
	return &HandshakeResult{Payload: payload, Send: second, Recv: first, RemoteStatic: r.rs, HandshakeHash: r.ss.h}, nil
}
