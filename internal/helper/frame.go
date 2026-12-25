// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package helper

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
)

// maxFrameBytes keeps a frame inside one message: it is base64'd into the
// answer, which is sealed to its control session and base64'd, then sealed
// to the channel and base64'd again (about 64/27 of it in all), and the
// relays and a device read at most 1 MiB a message. Held to MaxWire by
// TestTheLargestFrameFitsOnTheWire; Host.send refuses what still would not.
const maxFrameBytes = 400 << 10

// EncodeFrame makes the JPEG a frame answer carries: scaled to at most
// maxWidth (0 = as captured), then halved until it fits maxFrameBytes.
func EncodeFrame(img *image.RGBA, maxWidth int) (string, error) {
	if maxWidth > 0 && img.Bounds().Dx() > maxWidth {
		img = scaleTo(img, maxWidth)
	}
	for {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70}); err != nil {
			return "", err
		}
		if buf.Len() <= maxFrameBytes {
			return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
		}
		if img.Bounds().Dx() < 64 {
			return "", errors.New("frame too large to send")
		}
		img = scaleTo(img, img.Bounds().Dx()/2)
	}
}

// scaleTo shrinks img to width w (height in proportion), each pixel taken
// from its nearest source pixel: plain and quick, enough to read a dialog.
func scaleTo(src *image.RGBA, w int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	h := max(1, sh*w/sw)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := sb.Min.Y + y*sh/h
		for x := 0; x < w; x++ {
			sx := sb.Min.X + x*sw/w
			si := src.PixOffset(sx, sy)
			di := dst.PixOffset(x, y)
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}
