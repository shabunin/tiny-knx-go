//go:build !tinygo

package knxnet

import (
	"crypto/aes"
	"crypto/ecdh"
	"testing"
	"time"

	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/secure"
)

// Tests that need crypto/rand, which cortex-m-qemu and riscv-qemu do not have.

func TestSessionUnauthenticatedEviction(t *testing.T) {
	if got := (&SecureConfig{MaxSessions: 100000}).withDefaults().MaxSessions; got != 65535 {
		t.Fatalf("MaxSessions = %d, want 65535", got)
	}

	s := NewServer(ServerConfig{
		Control: serverEndpoint,
		Tunnels: []cemi.IndividualAddr{tunnelAddr},
		Device:  DeviceInfo{SerialNumber: [6]byte{0x00, 0xfa, 0xaa, 0xaa, 0xaa, 0xaa}},
		Secure: &SecureConfig{
			DeviceAuth:  deviceKey("trustme"),
			Users:       map[uint8][16]byte{2: userKey("tunnel")},
			MaxSessions: 2,
		},
	})

	startAndAuth := func(t *testing.T, port uint16, step time.Duration) uint16 {
		t.Helper()

		now := t0.Add(step)
		ep := HPAI{ProtocolUDP, [4]byte{10, 0, 0, 5}, port}

		priv, err := ecdh.X25519().GenerateKey(s.secure.Random)
		if err != nil {
			t.Fatal(err)
		}

		var pub [PublicKeySize]byte
		copy(pub[:], priv.PublicKey().Bytes())

		s.HandlePacket(now, ep, Encode(&SessionRequest{Control: ep, PublicKey: pub}))

		ev, ok := s.NextEvent()
		if !ok || ev.Kind != ServerSend {
			t.Fatalf("expected SessionResponse, got %+v (%v)", ev, ok)
		}

		svc, err := Decode(ev.Packet)
		if err != nil {
			t.Fatal(err)
		}

		resp := svc.(*SessionResponse)
		if resp.Session == 0 {
			return 0
		}

		peerPub, err := ecdh.X25519().NewPublicKey(resp.PublicKey[:])
		if err != nil {
			t.Fatal(err)
		}

		shared, err := priv.ECDH(peerPub)
		if err != nil {
			t.Fatal(err)
		}

		sessionKey := secure.SessionKey(shared)
		key, _ := aes.NewCipher(sessionKey[:])
		uk := userKey("tunnel")
		pw, _ := aes.NewCipher(uk[:])
		auth := &SessionAuthenticate{
			User: 2,
			MAC:  SessionAuthenticateMAC(pw, 2, &pub, &resp.PublicKey),
		}
		pkt := Wrap(key, resp.Session, secure.Nonce{Serial: s.config.Device.SerialNumber}, Encode(auth))
		s.HandlePacket(now, ep, pkt)

		for {
			if _, ok := s.NextEvent(); !ok {
				break
			}
		}

		return resp.Session
	}

	// Authenticate first session (occupies 1 of 2 slots).
	if id := startAndAuth(t, 50001, time.Second); id == 0 {
		t.Fatal("first authenticated session failed")
	}

	// Flood unauthenticated session requests; oldest unauth is evicted without disturbing auth session.
	for i := 0; i < 5; i++ {
		ep := HPAI{ProtocolUDP, [4]byte{10, 0, 0, 6}, uint16(51000 + i)}
		s.HandlePacket(t0.Add(time.Duration(2+i)*time.Second), ep, Encode(&SessionRequest{Control: ep, PublicKey: *key32(an159Public)}))

		ev, ok := s.NextEvent()
		if !ok {
			t.Fatalf("unauth request %d produced no event", i)
		}

		svc, err := Decode(ev.Packet)
		if err != nil || svc.(*SessionResponse).Session == 0 {
			t.Fatalf("unauth request %d got %+v, err=%v", i, svc, err)
		}
	}

	// Second authenticated session can still replace the remaining unauthenticated slot.
	if id := startAndAuth(t, 50002, 10*time.Second); id == 0 {
		t.Fatal("second authenticated session blocked by unauthenticated flood")
	}

	// Once all slots are authenticated, another SESSION_REQUEST is rejected cleanly.
	ep := HPAI{ProtocolUDP, [4]byte{10, 0, 0, 7}, 52000}
	s.HandlePacket(t0.Add(11*time.Second), ep, Encode(&SessionRequest{Control: ep, PublicKey: *key32(an159Public)}))

	ev, ok := s.NextEvent()
	if !ok {
		t.Fatal("expected rejection response")
	}

	if svc, _ := Decode(ev.Packet); svc.(*SessionResponse).Session != 0 {
		t.Errorf("expected Session=0 when all slots authenticated, got %+v", svc)
	}
}
