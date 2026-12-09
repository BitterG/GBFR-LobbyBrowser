package main

import (
	"bytes"
	"testing"

	"gbfr-lobby-browser/internal/gamejoin"
)

func TestEmbeddedXInputDLLPayload(t *testing.T) {
	if len(embeddedXInputDLL) < 100*1024 {
		t.Fatalf("embeddedXInputDLL unexpectedly small: %d bytes", len(embeddedXInputDLL))
	}
	if !bytes.HasPrefix(embeddedXInputDLL, []byte("MZ")) {
		t.Fatalf("embeddedXInputDLL missing PE MZ header")
	}
	if !bytes.Contains(embeddedXInputDLL, []byte(gamejoin.BridgeSignatureMarker)) {
		t.Fatalf("embeddedXInputDLL missing expected symbol marker %q", gamejoin.BridgeSignatureMarker)
	}
	if !bytes.Contains(embeddedXInputDLL, []byte(embeddedBridgeBuild)) {
		t.Fatalf("embeddedXInputDLL missing expected build string %q", embeddedBridgeBuild)
	}
}
