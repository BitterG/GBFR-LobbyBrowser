package main

import _ "embed"

// embeddedBridgeBuild matches kBridgeBuild in plugin/gbfr_join_bridge.cpp.
const embeddedBridgeBuild = "2026-12-09.3"

// embeddedXInputDLL holds the prebuilt companion xinput9_1_0.dll / gbfr_join_bridge.dll binary.
//
//go:embed plugin/xinput9_1_0.dll
var embeddedXInputDLL []byte
