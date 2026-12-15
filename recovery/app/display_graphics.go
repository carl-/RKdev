package main

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"os"
	"strings"
	"syscall"
	"unicode"
	"unsafe"
)

const setupWidth, setupHeight = 1280, 720
const (
	fbioVar    = 0x4600
	fbioFix    = 0x4602
	fbioBlank  = 0x4611
	kdMode     = 0x4b3a
	kdText     = 0
	kdGraphics = 1
	vtState    = 0x5603
)

type fbField struct{ offset, bits, reversed uint32 }
type fbVar struct {
	w, h, vw, vh, x, y, bpp, gray                      uint32
	red, green, blue, alpha                            fbField
	nonstd, activate, height, width, accel, pixelclock uint32
	timing                                             [10]uint32
	reserved                                           [4]uint32
}
type fbFix struct {
	id                    [16]byte
	smem                  uintptr
	len, typ, aux, visual uint32
	xpan, ypan, ywrap     uint16
	line                  uint32
	mmio                  uintptr
	mmioLen, accel        uint32
	caps                  uint16
	reserved              [2]uint16
}

type framebuffer struct {
	file       *os.File
	mem        []byte
	v          fbVar
	f          fbFix
	back       []byte
	prev       []byte
	prevValid  bool
	lutW, lutH int
	x0, x1, wx []int
	logoSrc    image.Image
	logoW      int
	logoH      int
	logoScaled *image.NRGBA
}

func (f *framebuffer) invalidate() {
	f.prevValid = false
}

func devIO(f *os.File, ctl, arg uintptr) error {
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ctl, arg)
	if err != 0 {
		return err
	}
	return nil
}

func devIOPtr(f *os.File, ctl uintptr, arg unsafe.Pointer) error {
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ctl, uintptr(arg))
	if err != 0 {
		return err
	}
	return nil
}

func openFramebuffer() (*framebuffer, error) {
	file, err := os.OpenFile("/dev/fb0", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	frame := &framebuffer{file: file}
	if err := frame.refresh(); err != nil {
		frame.close()
		return nil, err
	}
	return frame, nil
}

func (f *framebuffer) refresh() error {
	var v fbVar
	var fixed fbFix
	if err := devIOPtr(f.file, fbioVar, unsafe.Pointer(&v)); err != nil {
		return err
	}
	if err := devIOPtr(f.file, fbioFix, unsafe.Pointer(&fixed)); err != nil {
		return err
	}
	if f.mem != nil && v == f.v && fixed == f.f {
		return nil
	}
	if fixed.typ != 0 || fixed.visual != 2 || v.nonstd != 0 || v.gray != 0 ||
		(v.bpp != 16 && v.bpp != 24 && v.bpp != 32) ||
		v.w < 640 || v.h < 360 || v.w > 8192 || v.h > 8192 ||
		fixed.len == 0 || fixed.len > 256<<20 ||
		uint64(fixed.line)*(uint64(v.y)+uint64(v.h)) > uint64(fixed.len) ||
		(uint64(v.x)+uint64(v.w))*uint64(v.bpp/8) > uint64(fixed.line) {
		return fmt.Errorf("当前显示模式不支持本地界面")
	}
	for _, field := range []fbField{v.red, v.green, v.blue, v.alpha} {
		if field.reversed != 0 || field.bits > 8 || field.offset+field.bits > v.bpp {
			return fmt.Errorf("不支持的帧缓冲像素格式")
		}
	}
	mem, err := syscall.Mmap(int(f.file.Fd()), 0, int(fixed.len), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return err
	}
	if f.mem != nil {
		_ = syscall.Munmap(f.mem)
	}
	f.mem, f.v, f.f = mem, v, fixed
	f.back, f.prev, f.prevValid = nil, nil, false
	f.lutW, f.lutH = 0, 0
	f.logoScaled = nil
	return nil
}

func (f *framebuffer) close() {
	if f.mem != nil {
		_ = syscall.Munmap(f.mem)
	}
	_ = f.file.Close()
}

// scaleImageArea downscales (or resamples) src into dstW x dstH using true
// premultiplied-alpha area averaging so fine details remain sharp without aliasing.
func scaleImageArea(src image.Image, dstW, dstH int) *image.NRGBA {
	if src == nil || dstW <= 0 || dstH <= 0 {
		return nil
	}
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}
	// Flatten source into NRGBA once for fast direct slice access.
	nrgba := image.NewNRGBA(image.Rect(0, 0, srcW, srcH))
	draw.Draw(nrgba, nrgba.Bounds(), src, b.Min, draw.Src)

	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	scaleX := float64(srcW) / float64(dstW)
	scaleY := float64(srcH) / float64(dstH)

	for dy := range dstH {
		sy0 := float64(dy) * scaleY
		sy1 := float64(dy+1) * scaleY
		iy0 := max(0, int(sy0))
		iy1 := min(srcH, int(sy1+0.999999))
		if iy1 <= iy0 {
			iy1 = min(srcH, iy0+1)
		}
		for dx := range dstW {
			sx0 := float64(dx) * scaleX
			sx1 := float64(dx+1) * scaleX
			ix0 := max(0, int(sx0))
			ix1 := min(srcW, int(sx1+0.999999))
			if ix1 <= ix0 {
				ix1 = min(srcW, ix0+1)
			}
			var sumR, sumG, sumB, sumA, sumW float64
			for sy := iy0; sy < iy1; sy++ {
				wy := min(sy1, float64(sy+1)) - max(sy0, float64(sy))
				if wy <= 0 {
					continue
				}
				rowOff := sy * nrgba.Stride
				for sx := ix0; sx < ix1; sx++ {
					wx := min(sx1, float64(sx+1)) - max(sx0, float64(sx))
					if wx <= 0 {
						continue
					}
					w := wx * wy
					o := rowOff + sx*4
					a := float64(nrgba.Pix[o+3]) / 255.0
					sumR += float64(nrgba.Pix[o]) * a * w
					sumG += float64(nrgba.Pix[o+1]) * a * w
					sumB += float64(nrgba.Pix[o+2]) * a * w
					sumA += a * w
					sumW += w
				}
			}
			out := dy*dst.Stride + dx*4
			if sumW <= 0 || sumA <= 1e-6 {
				dst.Pix[out], dst.Pix[out+1], dst.Pix[out+2], dst.Pix[out+3] = 0, 0, 0, 0
				continue
			}
			avgA := sumA / sumW
			r := sumR / sumA
			g := sumG / sumA
			bl := sumB / sumA
			clamp := func(v float64) uint8 {
				if v < 0 {
					return 0
				}
				if v > 255 {
					return 255
				}
				return uint8(v + 0.5)
			}
			dst.Pix[out] = clamp(r)
			dst.Pix[out+1] = clamp(g)
			dst.Pix[out+2] = clamp(bl)
			dst.Pix[out+3] = clamp(avgA * 255.0)
		}
	}
	return dst
}

func (f *framebuffer) paint(src *image.RGBA, logo image.Image, logoRect image.Rectangle, logoDimmed bool) error {
	v := f.v
	pixelSize := int(v.bpp / 8)
	screenW, screenH := int(v.w), int(v.h)
	w, h := screenW, screenW*setupHeight/setupWidth
	if h > screenH {
		w, h = screenH*setupWidth/setupHeight, screenH
	}
	left, top := (screenW-w)/2, (screenH-h)/2
	stride := int(f.f.line)
	off := int(v.y)*stride + int(v.x)*pixelSize
	alpha := ((uint32(1) << v.alpha.bits) - 1) << v.alpha.offset
	alphaByte := byte(alpha >> 24)
	xrgb := v.red == (fbField{16, 8, 0}) && v.green == (fbField{8, 8, 0}) && v.blue == (fbField{0, 8, 0}) && pixelSize == 4
	component := func(c uint8, b fbField) uint32 {
		return (uint32(c) * ((1 << b.bits) - 1) / 255) << b.offset
	}

	// Render the complete physical frame (including the high-res native logo)
	// into an off-screen RAM buffer before copying changed rows into live /dev/fb0
	// scanout memory, completely eliminating two-pass flicker and uncached MMIO reads.
	frameBytes := screenH * stride
	if len(f.back) != frameBytes {
		f.back = make([]byte, frameBytes)
		f.prev = make([]byte, frameBytes)
		f.prevValid = false
	}

	if w == setupWidth && h == setupHeight {
		// Exact 1:1 native copy (e.g., 1280x720 display).
		for y := range screenH {
			row := f.back[y*stride : y*stride+screenW*pixelSize]
			if y < top || y >= top+h {
				clear(row)
				continue
			}
			clear(row[:left*pixelSize])
			clear(row[(left+w)*pixelSize:])
			in := src.Pix[(y-top)*src.Stride:]
			if xrgb {
				for i := range w {
					si := i * 4
					di := (i + left) * 4
					row[di], row[di+1], row[di+2], row[di+3] = in[si+2], in[si+1], in[si], alphaByte
				}
				continue
			}
			for i := range w {
				si := i * 4
				p := component(in[si], v.red) | component(in[si+1], v.green) | component(in[si+2], v.blue) | alpha
				di := (i + left) * pixelSize
				for b := range pixelSize {
					row[di+b] = byte(p >> (8 * b))
				}
			}
		}
	} else {
		// Fast 8-bit fixed-point bilinear resampling with cached horizontal LUT.
		if f.lutW != w || f.lutH != h || len(f.x0) != w {
			f.x0 = make([]int, w)
			f.x1 = make([]int, w)
			f.wx = make([]int, w)
			maxFx := (setupWidth - 1) * 256
			for i := range w {
				fx := ((i*2 + 1) * setupWidth * 256 / (w * 2)) - 128
				if fx < 0 {
					fx = 0
				} else if fx > maxFx {
					fx = maxFx
				}
				ix := fx >> 8
				ix1 := min(ix+1, setupWidth-1)
				f.x0[i], f.x1[i], f.wx[i] = ix*4, ix1*4, fx&255
			}
			f.lutW, f.lutH = w, h
		}
		x0, x1, wx := f.x0, f.x1, f.wx
		maxFy := (setupHeight - 1) * 256
		for y := range screenH {
			row := f.back[y*stride : y*stride+screenW*pixelSize]
			if y < top || y >= top+h {
				clear(row)
				continue
			}
			clear(row[:left*pixelSize])
			clear(row[(left+w)*pixelSize:])
			fy := (((y-top)*2 + 1) * setupHeight * 256 / (h * 2)) - 128
			if fy < 0 {
				fy = 0
			} else if fy > maxFy {
				fy = maxFy
			}
			iy := fy >> 8
			iy1 := min(iy+1, setupHeight-1)
			wy := fy & 255
			wy0 := 256 - wy
			in0 := src.Pix[iy*src.Stride:]
			in1 := src.Pix[iy1*src.Stride:]
			if xrgb {
				for i := range w {
					a0, a1, wx1 := x0[i], x1[i], wx[i]
					wx0 := 256 - wx1
					r := ((int(in0[a0])*wx0+int(in0[a1])*wx1)*wy0 + (int(in1[a0])*wx0+int(in1[a1])*wx1)*wy + 32768) >> 16
					g := ((int(in0[a0+1])*wx0+int(in0[a1+1])*wx1)*wy0 + (int(in1[a0+1])*wx0+int(in1[a1+1])*wx1)*wy + 32768) >> 16
					b := ((int(in0[a0+2])*wx0+int(in0[a1+2])*wx1)*wy0 + (int(in1[a0+2])*wx0+int(in1[a1+2])*wx1)*wy + 32768) >> 16
					di := (i + left) * 4
					row[di], row[di+1], row[di+2], row[di+3] = byte(b), byte(g), byte(r), alphaByte
				}
				continue
			}
			for i := range w {
				a0, a1, wx1 := x0[i], x1[i], wx[i]
				wx0 := 256 - wx1
				r := uint8(((int(in0[a0])*wx0+int(in0[a1])*wx1)*wy0 + (int(in1[a0])*wx0+int(in1[a1])*wx1)*wy + 32768) >> 16)
				g := uint8(((int(in0[a0+1])*wx0+int(in0[a1+1])*wx1)*wy0 + (int(in1[a0+1])*wx0+int(in1[a1+1])*wx1)*wy + 32768) >> 16)
				b := uint8(((int(in0[a0+2])*wx0+int(in0[a1+2])*wx1)*wy0 + (int(in1[a0+2])*wx0+int(in1[a1+2])*wx1)*wy + 32768) >> 16)
				p := component(r, v.red) | component(g, v.green) | component(b, v.blue) | alpha
				di := (i + left) * pixelSize
				for bi := range pixelSize {
					row[di+bi] = byte(p >> (8 * bi))
				}
			}
		}
	}

	// Composite the brand logo into the off-screen RAM buffer at native physical pixels.
	if logo != nil && !logoRect.Empty() {
		dstX := left + logoRect.Min.X*w/setupWidth
		dstY := top + logoRect.Min.Y*h/setupHeight
		dstW := max(1, logoRect.Dx()*w/setupWidth)
		dstH := max(1, logoRect.Dy()*h/setupHeight)
		if f.logoScaled == nil || f.logoSrc != logo || f.logoW != dstW || f.logoH != dstH {
			f.logoScaled = scaleImageArea(logo, dstW, dstH)
			f.logoSrc, f.logoW, f.logoH = logo, dstW, dstH
		}
		if f.logoScaled != nil {
			// Match modal backdrop overlay (0x040812 @ alpha 165) when a dialog is open.
			const dimA, dimInv = 165, 255 - 165
			const dimR, dimG, dimB = 0x04, 0x08, 0x12
			for ly := range dstH {
				sy := dstY + ly
				if sy < 0 || sy >= screenH {
					continue
				}
				row := f.back[sy*stride : sy*stride+screenW*pixelSize]
				lrow := f.logoScaled.Pix[ly*f.logoScaled.Stride:]
				for lx := range dstW {
					sx := dstX + lx
					if sx < 0 || sx >= screenW {
						continue
					}
					lo := lx * 4
					a := int(lrow[lo+3])
					if a == 0 {
						continue
					}
					lr, lg, lb := int(lrow[lo]), int(lrow[lo+1]), int(lrow[lo+2])
					if logoDimmed {
						lr = (lr*dimInv + dimR*dimA + 127) / 255
						lg = (lg*dimInv + dimG*dimA + 127) / 255
						lb = (lb*dimInv + dimB*dimA + 127) / 255
					}
					if xrgb {
						di := sx * 4
						if a == 255 {
							row[di], row[di+1], row[di+2], row[di+3] = byte(lb), byte(lg), byte(lr), alphaByte
						} else {
							inv := 255 - a
							row[di] = byte((lb*a + int(row[di])*inv + 127) / 255)
							row[di+1] = byte((lg*a + int(row[di+1])*inv + 127) / 255)
							row[di+2] = byte((lr*a + int(row[di+2])*inv + 127) / 255)
							row[di+3] = alphaByte
						}
						continue
					}
					cx := clampInt((sx-left)*setupWidth/w, 0, setupWidth-1)
					cy := clampInt((sy-top)*setupHeight/h, 0, setupHeight-1)
					bg := src.RGBAAt(cx, cy)
					inv := 255 - a
					rr := uint8((lr*a + int(bg.R)*inv + 127) / 255)
					gg := uint8((lg*a + int(bg.G)*inv + 127) / 255)
					bb := uint8((lb*a + int(bg.B)*inv + 127) / 255)
					p := component(rr, v.red) | component(gg, v.green) | component(bb, v.blue) | alpha
					di := sx * pixelSize
					for bi := range pixelSize {
						row[di+bi] = byte(p >> (8 * bi))
					}
				}
			}
		}
	}

	// Flush only modified rows to live /dev/fb0 scanout memory in a single atomic pass.
	wasValid := f.prevValid
	rowBytes := screenW * pixelSize
	for y := range screenH {
		rs := y * stride
		re := rs + rowBytes
		if !wasValid || !bytes.Equal(f.back[rs:re], f.prev[rs:re]) {
			copy(f.mem[off+rs:off+re], f.back[rs:re])
			copy(f.prev[rs:re], f.back[rs:re])
		}
	}
	f.prevValid = true

	// Unblank display on first paint or after console handoff (avoid spamming FBIOBLANK every frame).
	if !wasValid && f.file != nil {
		return devIO(f.file, fbioBlank, 0)
	}
	return nil
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

type setupTTY struct {
	file  *os.File
	state syscall.Termios
}

func openSetupTTY() (*setupTTY, error) {
	f, err := os.OpenFile("/dev/tty1", os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	t := &setupTTY{file: f}
	if err := devIOPtr(f, syscall.TCGETS, unsafe.Pointer(&t.state)); err != nil {
		f.Close()
		return nil, err
	}
	if err := t.graphics(); err != nil {
		f.Close()
		return nil, err
	}
	return t, nil
}

func (t *setupTTY) graphics() error {
	raw := t.state
	raw.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.IEXTEN | syscall.ISIG
	raw.Iflag &^= syscall.IXON | syscall.ICRNL
	if err := devIOPtr(t.file, syscall.TCSETS, unsafe.Pointer(&raw)); err != nil {
		return err
	}
	if err := devIO(t.file, kdMode, kdGraphics); err != nil {
		t.text()
		return err
	}
	return nil
}

func (t *setupTTY) text() {
	_ = devIO(t.file, kdMode, kdText)
	_ = devIOPtr(t.file, syscall.TCSETS, unsafe.Pointer(&t.state))
}

func (t *setupTTY) active() bool {
	var status [3]uint16
	return devIOPtr(t.file, vtState, unsafe.Pointer(&status)) == nil && status[0] == 1
}

//go:embed display/setup-font.gz
var setupFontData string

type setupGlyph struct {
	width  int
	bitmap []byte
}

type setupPainter struct {
	image      *image.RGBA
	glyphs     map[rune]setupGlyph
	logo       image.Image
	logoRect   image.Rectangle
	logoDimmed bool
}

func newSetupPainter() (*setupPainter, error) {
	f, err := gzip.NewReader(strings.NewReader(setupFontData))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	p := &setupPainter{
		image:  image.NewRGBA(image.Rect(0, 0, setupWidth, setupHeight)),
		glyphs: map[rune]setupGlyph{},
	}
	for len(raw) > 0 {
		if len(raw) < 5 {
			return nil, fmt.Errorf("invalid setup font")
		}
		ch, w := rune(binary.LittleEndian.Uint32(raw)), int(raw[4])
		size := 5 + w*23
		if w < 3 || w > 22 || size > len(raw) {
			return nil, fmt.Errorf("invalid setup glyph")
		}
		p.glyphs[ch] = setupGlyph{w, raw[5:size]}
		raw = raw[size:]
	}
	if img, err := resFS.Open("res/boot-mark.png"); err == nil {
		p.logo, _ = png.Decode(img)
		img.Close()
	}
	return p, nil
}

func setupColor(rgb uint32) color.RGBA {
	return color.RGBA{uint8(rgb >> 16), uint8(rgb >> 8), uint8(rgb), 255}
}

func (p *setupPainter) setPixel(x, y int, c color.RGBA) {
	if x < 0 || y < 0 || x >= setupWidth || y >= setupHeight {
		return
	}
	o := y*p.image.Stride + x*4
	p.image.Pix[o], p.image.Pix[o+1], p.image.Pix[o+2], p.image.Pix[o+3] = c.R, c.G, c.B, 255
}

func (p *setupPainter) blendPixel(x, y int, c color.RGBA, a int) {
	if a <= 0 || x < 0 || y < 0 || x >= setupWidth || y >= setupHeight {
		return
	}
	o := y*p.image.Stride + x*4
	if a >= 255 {
		p.image.Pix[o], p.image.Pix[o+1], p.image.Pix[o+2], p.image.Pix[o+3] = c.R, c.G, c.B, 255
		return
	}
	inv := 255 - a
	p.image.Pix[o] = byte((int(p.image.Pix[o])*inv + int(c.R)*a + 127) / 255)
	p.image.Pix[o+1] = byte((int(p.image.Pix[o+1])*inv + int(c.G)*a + 127) / 255)
	p.image.Pix[o+2] = byte((int(p.image.Pix[o+2])*inv + int(c.B)*a + 127) / 255)
}

func (p *setupPainter) box(x, y, w, h int, rgb uint32) {
	if w <= 0 || h <= 0 {
		return
	}
	draw.Draw(p.image, image.Rect(x, y, x+w, y+h), image.NewUniform(setupColor(rgb)), image.Point{}, draw.Src)
}

func (p *setupPainter) blendBox(x, y, w, h int, rgb uint32, alpha uint8) {
	if w <= 0 || h <= 0 || alpha == 0 {
		return
	}
	x0, y0 := max(0, x), max(0, y)
	x1, y1 := min(setupWidth, x+w), min(setupHeight, y+h)
	c := setupColor(rgb)
	a, inv := int(alpha), 255-int(alpha)
	for py := y0; py < y1; py++ {
		row := p.image.Pix[py*p.image.Stride:]
		for px := x0; px < x1; px++ {
			o := px * 4
			row[o] = byte((int(row[o])*inv + int(c.R)*a + 127) / 255)
			row[o+1] = byte((int(row[o+1])*inv + int(c.G)*a + 127) / 255)
			row[o+2] = byte((int(row[o+2])*inv + int(c.B)*a + 127) / 255)
		}
	}
}

func (p *setupPainter) roundBox(x, y, w, h, r int, rgb uint32) {
	if w <= 0 || h <= 0 {
		return
	}
	if r <= 0 {
		p.box(x, y, w, h, rgb)
		return
	}
	r = min(r, min(w/2, h/2))
	c := setupColor(rgb)
	// Fast center spans
	p.box(x+r, y, w-2*r, h, rgb)
	p.box(x, y+r, r, h-2*r, rgb)
	p.box(x+w-r, y+r, r, h-2*r, rgb)
	// Anti-aliased 4 corners (4x4 supersampling per corner pixel)
	rf := float64(r)
	for dy := range r {
		for dx := range r {
			hits := 0
			for sy := range 4 {
				fy := float64(r-1-dy) + (float64(sy)+0.5)/4.0
				for sx := range 4 {
					fx := float64(r-1-dx) + (float64(sx)+0.5)/4.0
					if fx*fx+fy*fy <= rf*rf {
						hits++
					}
				}
			}
			if hits == 0 {
				continue
			}
			a := hits * 255 / 16
			p.blendPixel(x+dx, y+dy, c, a)
			p.blendPixel(x+w-1-dx, y+dy, c, a)
			p.blendPixel(x+dx, y+h-1-dy, c, a)
			p.blendPixel(x+w-1-dx, y+h-1-dy, c, a)
		}
	}
}

func (p *setupPainter) borderBox(x, y, w, h, r int, bg, border uint32) {
	if w <= 2 || h <= 2 {
		p.roundBox(x, y, w, h, r, border)
		return
	}
	p.roundBox(x, y, w, h, r, border)
	p.roundBox(x+1, y+1, w-2, h-2, max(0, r-1), bg)
}

func (p *setupPainter) circle(cx, cy, r int, rgb uint32) {
	if r <= 0 {
		return
	}
	c := setupColor(rgb)
	rf := float64(r)
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			hits := 0
			for sy := range 4 {
				fy := float64(dy) + (float64(sy)-1.5)/4.0
				for sx := range 4 {
					fx := float64(dx) + (float64(sx)-1.5)/4.0
					if fx*fx+fy*fy <= rf*rf {
						hits++
					}
				}
			}
			if hits > 0 {
				p.blendPixel(cx+dx, cy+dy, c, hits*255/16)
			}
		}
	}
}

func (p *setupPainter) chevronRight(x, cy int, rgb uint32) {
	c := setupColor(rgb)
	for i := range 5 {
		p.setPixel(x+i, cy-4+i, c)
		p.setPixel(x+i+1, cy-4+i, c)
		p.setPixel(x+i, cy+4-i, c)
		p.setPixel(x+i+1, cy+4-i, c)
	}
}

func (p *setupPainter) progressBar(x, y, w, h int, ratio float64, track, fill uint32) {
	if w <= 0 || h <= 0 {
		return
	}
	r := h / 2
	p.roundBox(x, y, w, h, r, track)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	fw := int(float64(w)*ratio + 0.5)
	if fw > 0 {
		if fw < h {
			fw = min(w, h)
		}
		p.roundBox(x, y, fw, h, r, fill)
	}
}

func (p *setupPainter) width(s string) int {
	w := 0
	for _, ch := range s {
		if unicode.IsControl(ch) {
			ch = ' '
		}
		g, ok := p.glyphs[ch]
		if !ok {
			g = p.glyphs['?']
		}
		w += g.width
	}
	return w
}

func isASCIIWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '_' || r == '.' || r == '/' || r == ':'
}

func isLineStartForbidden(r rune) bool {
	switch r {
	case '。', '，', '、', '；', '：', '）', ')', '」', '》', '！', '？', '.', ',', ';', ':', ']', '】':
		return true
	}
	return false
}

func (p *setupPainter) wrap(x, y, limit, lines int, s string, rgb uint32) int {
	drawn := 0
	maxW := limit - x
	for drawn < lines && s != "" {
		if s[0] == '\n' {
			s = s[1:]
			drawn++
			continue
		}
		n, w := 0, 0
		lastSafe := 0
		prevWord := false
		for i, ch := range s {
			if ch == '\n' {
				n = i
				break
			}
			cw := p.width(string(ch))
			inWord := isASCIIWordRune(ch)
			if i > 0 && !isLineStartForbidden(ch) && !(prevWord && inWord) {
				lastSafe = i
			}
			if w+cw > maxW && i > 0 {
				if isLineStartForbidden(ch) && w+cw <= maxW+12 {
					// Allow trailing CJK punctuation to hang slightly instead of orphaning on the next line.
					w += cw
					n = i + len(string(ch))
					break
				}
				if lastSafe > 0 && (!inWord || prevWord) {
					n = lastSafe
				} else {
					n = i
				}
				break
			}
			w += cw
			prevWord = inWord
			n = len(s)
		}
		if n == 0 {
			break
		}
		p.text(x, y+drawn*25, limit+12, strings.TrimRight(s[:n], " "), rgb)
		rest := s[n:]
		if strings.HasPrefix(rest, "\n") {
			rest = rest[1:]
		} else {
			rest = strings.TrimLeft(rest, " ")
		}
		s = rest
		drawn++
	}
	return drawn
}

func (p *setupPainter) text(x, y, limit int, s string, rgb uint32) int {
	c := setupColor(rgb)
	startX := x
	for _, ch := range s {
		if unicode.IsControl(ch) {
			ch = ' '
		}
		g, ok := p.glyphs[ch]
		if !ok {
			g = p.glyphs['?']
		}
		if x+g.width > limit {
			break
		}
		for gy := range 23 {
			if y+gy < 0 || y+gy >= setupHeight {
				continue
			}
			px := p.image.Pix[(y+gy)*p.image.Stride+x*4:]
			src := g.bitmap[gy*g.width:]
			for gx := range g.width {
				a := int(src[gx])
				if a == 0 {
					continue
				}
				i := 4 * gx
				px[i] = byte((int(px[i])*(255-a) + int(c.R)*a + 127) / 255)
				px[i+1] = byte((int(px[i+1])*(255-a) + int(c.G)*a + 127) / 255)
				px[i+2] = byte((int(px[i+2])*(255-a) + int(c.B)*a + 127) / 255)
			}
		}
		x += g.width
	}
	return x - startX
}

func (p *setupPainter) textEllipsis(x, y, limit int, s string, rgb uint32) int {
	if limit <= x {
		return 0
	}
	if p.width(s) <= limit-x {
		return p.text(x, y, limit, s, rgb)
	}
	ell := "…"
	ellW := p.width(ell)
	if limit-x <= ellW {
		return 0
	}
	maxW := limit - x - ellW
	w := 0
	cut := 0
	for i, ch := range s {
		cw := p.width(string(ch))
		if w+cw > maxW {
			break
		}
		w += cw
		cut = i + len(string(ch))
	}
	return p.text(x, y, limit, s[:cut]+ell, rgb)
}

func (p *setupPainter) textCenter(x, y, w int, s string, rgb uint32) {
	tw := p.width(s)
	tx := x + max(0, (w-tw)/2)
	p.textEllipsis(tx, y, x+w-4, s, rgb)
}

func (p *setupPainter) textRight(right, y, minX int, s string, rgb uint32) int {
	tw := p.width(s)
	x := max(minX, right-tw)
	return p.textEllipsis(x, y, right, s, rgb)
}

func (p *setupPainter) pill(x, y int, label string, fg, bg, border uint32) int {
	const padX = 11
	w := p.width(label) + padX*2
	p.borderBox(x, y, w, 28, 6, bg, border)
	p.text(x+padX, y+2, x+w-padX+2, label, fg)
	return w
}

func (p *setupPainter) pillRight(right, y int, label string, fg, bg, border uint32) int {
	const padX = 11
	w := p.width(label) + padX*2
	x := right - w
	p.borderBox(x, y, w, 28, 6, bg, border)
	p.text(x+padX, y+2, right-padX+2, label, fg)
	return x
}

func (p *setupPainter) mark(rect image.Rectangle) {
	// Record the logical logo rect; framebuffer.paint composites the high-res
	// area-averaged logo directly at native physical pixels over the clean header
	// background so semi-transparent edges are never double-blended.
	p.logoRect = rect
}
