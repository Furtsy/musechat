package proto

import "testing"

func TestServiceFrameResetRoundTrip(t *testing.T) {
	raw := EncodeServiceFrameReset(42, Reset{Code: 1, Reason: "cancelled"})
	frame, err := DecodeServiceFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if frame.StreamID != 42 || frame.Reset == nil || frame.Reset.Code != 1 || frame.Reset.Reason != "cancelled" {
		t.Fatalf("frame = %#v reset = %#v", frame, frame.Reset)
	}
}
