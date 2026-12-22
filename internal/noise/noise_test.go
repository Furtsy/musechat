package noise

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"testing"
)

func TestDHSymmetry(t *testing.T) {
	a, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	b, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	ab, err := DH(a.Priv, b.Pub)
	if err != nil {
		t.Fatal(err)
	}
	ba, err := DH(b.Priv, a.Pub)
	if err != nil {
		t.Fatal(err)
	}
	if ab != ba {
		t.Fatal("X25519 shared secrets differ")
	}
}

func TestHKDFSplits(t *testing.T) {
	ck := bytes.Repeat([]byte{0x42}, 32)
	first, second, err := HKDF(ck, []byte("input"))
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("HKDF outputs are identical")
	}
	if first == [32]byte{} || second == [32]byte{} {
		t.Fatal("HKDF output is empty")
	}
}

func TestSymmetricStateEncrypts(t *testing.T) {
	ss := NewSymmetricState(Protocol)
	ss.MixHash(nil)
	if err := ss.MixKey(bytes.Repeat([]byte{1}, 32)); err != nil {
		t.Fatal(err)
	}
	ad := []byte("associated")
	plaintext := []byte("hello noise")
	ciphertext, err := ss.EncryptAndHash(plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(ciphertext, plaintext) {
		t.Fatal("plaintext was not encrypted")
	}
	// A fresh state with the same inputs must decrypt the same bytes.
	other := NewSymmetricState(Protocol)
	other.MixHash(nil)
	if err := other.MixKey(bytes.Repeat([]byte{1}, 32)); err != nil {
		t.Fatal(err)
	}
	got, err := other.DecryptAndHash(ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("decrypted %q, want %q", got, plaintext)
	}
	_ = ad
}

func TestXXHandshakeAndTransport(t *testing.T) {
	initiator, err := NewInitiator()
	if err != nil {
		t.Fatal(err)
	}
	responder, err := NewResponder()
	if err != nil {
		t.Fatal(err)
	}

	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	payload1 := append([]byte{0x0a, 0x20}, nonce...)
	message1, err := initiator.WriteMessage1(payload1)
	if err != nil {
		t.Fatal(err)
	}
	got1, err := responder.ReadMessage1(message1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got1, payload1) {
		t.Fatal("responder did not receive message-1 payload")
	}

	attestation := []byte("mock-attestation")
	message2, err := responder.WriteMessage2(attestation)
	if err != nil {
		t.Fatal(err)
	}
	got2, err := initiator.ReadMessage2(message2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got2, attestation) {
		t.Fatalf("attestation = %q, want %q", got2, attestation)
	}

	message3, initResult, err := initiator.WriteMessage3(nil)
	if err != nil {
		t.Fatal(err)
	}
	respResult, err := responder.ReadMessage3(message3)
	if err != nil {
		t.Fatal(err)
	}
	if initResult.HandshakeHash != respResult.HandshakeHash {
		t.Fatal("handshake hashes differ")
	}

	plaintext := make([]byte, 70_000)
	if _, err := rand.Read(plaintext); err != nil {
		t.Fatal(err)
	}
	ciphertext, err := initResult.Send.Encrypt(nil, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	decrypted, err := respResult.Recv.Decrypt(nil, ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decrypted, plaintext) {
		t.Fatal("initiator -> responder payload mismatch")
	}

	reply := []byte("hello from the responder")
	ciphertext, err = respResult.Send.Encrypt(nil, reply)
	if err != nil {
		t.Fatal(err)
	}
	decrypted, err = initResult.Recv.Decrypt(nil, ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decrypted, reply) {
		t.Fatal("responder -> initiator payload mismatch")
	}
}

func TestXXRejectsTamperedMessage(t *testing.T) {
	initiator, err := NewInitiator()
	if err != nil {
		t.Fatal(err)
	}
	responder, err := NewResponder()
	if err != nil {
		t.Fatal(err)
	}
	message1, err := initiator.WriteMessage1([]byte("nonce"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := responder.ReadMessage1(message1); err != nil {
		t.Fatal(err)
	}
	message2, err := responder.WriteMessage2([]byte("attestation"))
	if err != nil {
		t.Fatal(err)
	}
	message2[40] ^= 0x80
	if _, err := initiator.ReadMessage2(message2); err == nil {
		t.Fatal("tampered message 2 was accepted")
	}
}

func TestCipherStateRejectsReplay(t *testing.T) {
	key := [32]byte{1, 2, 3}
	sender, err := NewCipherState(key)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := NewCipherState(key)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := sender.Encrypt([]byte("ad"), []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.Decrypt([]byte("ad"), ciphertext); err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.Decrypt([]byte("ad"), ciphertext); err == nil {
		t.Fatal("replayed ciphertext was accepted")
	}
}

func TestHKDFMatchesManualConstruction(t *testing.T) {
	mac := func(key, data []byte) []byte {
		h := hmac.New(sha256.New, key)
		h.Write(data)
		return h.Sum(nil)
	}
	for _, ikm := range [][]byte{nil, []byte("input"), bytes.Repeat([]byte{7}, 32)} {
		ck := bytes.Repeat([]byte{0x42}, 32)
		prk := mac(ck, ikm)
		t1 := mac(prk, []byte{1})
		t2 := mac(prk, append(append([]byte{}, t1...), 2))
		first, second, err := HKDF(ck, ikm)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first[:], t1) || !bytes.Equal(second[:], t2) {
			t.Fatalf("HKDF output differs from manual construction for ikm %x", ikm)
		}
	}
}

func TestFailedReadPoisonsHandshake(t *testing.T) {
	initiator, err := NewInitiator()
	if err != nil {
		t.Fatal(err)
	}
	responder, err := NewResponder()
	if err != nil {
		t.Fatal(err)
	}
	message1, err := initiator.WriteMessage1([]byte("nonce"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := responder.ReadMessage1(message1); err != nil {
		t.Fatal(err)
	}
	message2, err := responder.WriteMessage2([]byte("attestation"))
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), message2...)
	tampered[40] ^= 0x80
	if _, err := initiator.ReadMessage2(tampered); err == nil {
		t.Fatal("tampered message 2 was accepted")
	}
	if _, err := initiator.ReadMessage2(message2); err == nil {
		t.Fatal("retry after a failed read must be rejected")
	}
}

func TestShortMessageDoesNotPoison(t *testing.T) {
	initiator, _ := NewInitiator()
	responder, _ := NewResponder()
	message1, _ := initiator.WriteMessage1([]byte("nonce"))
	if _, err := responder.ReadMessage1(message1[:10]); err == nil {
		t.Fatal("short message accepted")
	}
	if _, err := responder.ReadMessage1(message1); err != nil {
		t.Fatalf("retry after a short message failed: %v", err)
	}
}
