// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"math/rand"
	"testing"
)

func decodeFrame(t *testing.T, s string) image.Image {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestEncodeFrameScalesToMaxWidth(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 400, 200))
	for i := range src.Pix {
		src.Pix[i] = 200
	}
	s, err := EncodeFrame(src, 100)
	if err != nil {
		t.Fatal(err)
	}
	if b := decodeFrame(t, s).Bounds(); b.Dx() != 100 || b.Dy() != 50 {
		t.Fatalf("scaled to %v, want 100x50", b)
	}
	s, _ = EncodeFrame(src, 0)
	if b := decodeFrame(t, s).Bounds(); b.Dx() != 400 {
		t.Fatalf("unscaled frame is %v", b)
	}
}

func TestEncodeFrameFitsTheMessage(t *testing.T) {
	// Noise does not compress: the frame must still come out under the cap.
	src := image.NewRGBA(image.Rect(0, 0, 1800, 1200))
	r := rand.New(rand.NewSource(1))
	r.Read(src.Pix)
	s, err := EncodeFrame(src, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := base64.StdEncoding.DecodeString(s)
	if len(b) > maxFrameBytes {
		t.Fatalf("frame %d bytes, cap %d", len(b), maxFrameBytes)
	}
	if w := decodeFrame(t, s).Bounds().Dx(); w >= 1800 {
		t.Fatalf("noise frame was not scaled down (width %d)", w)
	}
}
