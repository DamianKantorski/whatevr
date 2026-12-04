package vaxis

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"strconv"
	"sync/atomic"

	"go.rockorager.dev/vaxis/log"
	"go.rockorager.dev/vaxis/octreequant"
	"go.rockorager.dev/vaxis/sixel"
	xdraw "golang.org/x/image/draw"
)

// Alpha value that we consider to be transparent enough to use default
// background color
const transparentEnough = 50

const (
	noGraphics = iota
	fullBlock
	halfBlock
	sixelGraphics
	kitty
)

func atomicLoad(val *int32) bool {
	return atomic.LoadInt32(val) == 1
}

func atomicStore(addr *int32, val bool) {
	if val {
		atomic.StoreInt32(addr, 1)
		return
	}
	atomic.StoreInt32(addr, 0)
}

// Image is a static image on the screen
type Image interface {
	// Draw draws the [Image] to the [Window]. The image will not be drawn
	// if it is larger than the window
	Draw(Window)
	// Destroy removes an image from memory. Call when done with this image
	Destroy()
	// Resizes the image to fit within the provided area. The image will not
	// be upscaled, nor will it's aspect ratio be changed
	Resize(w int, h int)
	// CellSize is the current cell size of the encoded image
	CellSize() (w int, h int)
}

// RemoveImage removes any active placements for img from future renders.
func (vx *Vaxis) RemoveImage(img Image) {
	id, ok := imageID(img)
	if !ok {
		return
	}
	vx.removeImagePlacement(id)
}

func imageID(img Image) (uint64, bool) {
	switch img := img.(type) {
	case *KittyImage:
		return img.id, true
	case *Sixel:
		return img.id, true
	case *FullBlockImage, *HalfBlockImage:
		return 0, false
	default:
		return 0, false
	}
}

func (vx *Vaxis) removeImagePlacement(id uint64) {
	for key := range vx.graphicsNext {
		if key.id == id {
			delete(vx.graphicsNext, key)
		}
	}
}

// BeginGraphicsFrame clears placements staged by the previous frame. Call it
// before drawing a frame when rendering can be suppressed by visibility
// reports.
func (vx *Vaxis) BeginGraphicsFrame() {
	vx.graphicsNext = map[placementKey]placer{}
}

// place stages a placement for the next frame.
func (vx *Vaxis) place(key placementKey, p placer) {
	if vx.graphicsNext == nil {
		vx.graphicsNext = map[placementKey]placer{}
	}
	vx.graphicsNext[key] = p
}

// NewImage creates a new image using the highest quality renderer the terminal
// is capable of
func (vx *Vaxis) NewImage(img image.Image) (Image, error) {
	switch vx.graphicsProtocol {
	case fullBlock:
		return vx.NewFullBlockImage(img), nil
	case halfBlock:
		return vx.NewHalfBlockImage(img), nil
	case sixelGraphics:
		return vx.NewSixel(img), nil
	case kitty:
		return vx.NewKittyGraphic(img), nil
	default:
		return nil, fmt.Errorf("no supported image protocol")
	}
}

type KittyImage struct {
	vx    *Vaxis
	img   image.Image
	id    uint64
	w     int
	h     int
	pw    int // encoded width in pixels
	ph    int // encoded height in pixels
	reqW  int
	reqH  int
	reqPW int
	reqPH int
	xOff  int // placement offset within the first cell, pixels
	yOff  int
	z     int32 // kitty z index; negative draws under the terminal's text
	// The part of the image to show, in pixels. Zero width means all of it.
	srcX, srcY, srcW, srcH int
	cellPixW               int
	cellPixH               int
	uploaded               int32
	encoding               int32
	buf                    *bytes.Buffer
	// raw is straight (non premultiplied) rgba, set instead of buf when the
	// image goes out as f=32 rather than a png.
	raw []byte
}

func (vx *Vaxis) NewKittyGraphic(img image.Image) *KittyImage {
	log.Trace("new kitty image")
	k := &KittyImage{
		vx:  vx,
		img: img,
		id:  vx.nextGraphicID(),
		buf: bytes.NewBuffer(nil),
	}
	return k
}

// NewKittyPixels wraps an image that is already exactly the size it will be
// drawn at. Unlike [KittyImage.Resize] and [KittyImage.ResizePixels] it never
// resamples, and an [image.NRGBA] goes out as raw straight-alpha rgba instead
// of a png, through shared memory when the terminal can read ours. That is the
// path for anything we rasterised ourselves, where a resample would only blur
// it and a png round trip is pure cost.
func (vx *Vaxis) NewKittyPixels(img image.Image) *KittyImage {
	k := vx.NewKittyGraphic(img)
	cellPixW, cellPixH := vx.cellPixelSize()
	k.cellPixW = cellPixW
	k.cellPixH = cellPixH
	max := img.Bounds().Max
	k.pw, k.ph = max.X, max.Y
	k.w, k.h = 1, 1
	if cellPixW > 0 {
		k.w = (max.X + cellPixW - 1) / cellPixW
	}
	if cellPixH > 0 {
		k.h = (max.Y + cellPixH - 1) / cellPixH
	}
	if nrgba, ok := img.(*image.NRGBA); ok && nrgba.Stride == 4*max.X {
		k.raw = nrgba.Pix
		return k
	}
	k.encode(img)
	return k
}

// Draw draws the [Image] to the [Window].
func (k *KittyImage) Draw(win Window) {
	if atomicLoad(&k.encoding) {
		return
	}
	if k.reqW != 0 && k.reqH != 0 && k.cellSizeChanged() {
		k.Resize(k.reqW, k.reqH)
		return
	}
	col, row := win.Origin()
	log.Trace("placing kitty image at cell %d,%d", col, row)
	w, h := k.w, k.h
	if k.srcW > 0 && k.cellPixW > 0 && k.cellPixH > 0 {
		w = (k.srcW + k.cellPixW - 1) / k.cellPixW
		h = (k.srcH + k.cellPixH - 1) / k.cellPixH
	}
	k.vx.place(placementKey{
		col:  col,
		row:  row,
		id:   k.id,
		w:    w,
		h:    h,
		xOff: k.xOff,
		yOff: k.yOff,
		z:    k.z,
		srcX: k.srcX,
		srcY: k.srcY,
		srcW: k.srcW,
		srcH: k.srcH,
	}, k)
}

// writePlacement uploads the image if it has not gone out yet, then places it.
// q=2 here and on the delete: placements happen every frame and there is
// nothing to learn from the reply. Transmissions take q=1 so a failed one
// still reports; kitty unlinks the shm object on success, so a silent failure
// would leak a file per redraw.
func (k *KittyImage) writePlacement(w io.Writer, p placementKey) {
	if !atomicLoad(&k.uploaded) {
		if len(k.raw) > 0 {
			k.writeRaw(w)
		} else {
			_, _ = w.Write(k.buf.Bytes())
			k.buf.Reset()
		}
		atomicStore(&k.uploaded, true)
	}
	buf := [96]byte{}
	_, _ = w.Write(appendPlacement(buf[:0], k.id, p))
}

func (k *KittyImage) deletePlacement(w io.Writer, p placementKey) {
	buf := [48]byte{}
	_, _ = w.Write(appendDeletePlacement(buf[:0], k.id, p))
}

// appendPlacement builds a placement command. Built by hand rather than with
// fmt because it runs for every placement on every frame, and each optional
// key would otherwise double the number of format strings.
func appendPlacement(b []byte, id uint64, p placementKey) []byte {
	b = append(b, "\x1B_Ga=p,i="...)
	b = strconv.AppendUint(b, id, 10)
	b = append(b, ",p="...)
	b = strconv.AppendUint(b, uint64(p.pid()), 10)
	b = append(b, ",C=1,q=2"...)
	if p.xOff > 0 {
		b = append(b, ",X="...)
		b = strconv.AppendInt(b, int64(p.xOff), 10)
	}
	if p.yOff > 0 {
		b = append(b, ",Y="...)
		b = strconv.AppendInt(b, int64(p.yOff), 10)
	}
	if p.z != 0 {
		b = append(b, ",z="...)
		b = strconv.AppendInt(b, int64(p.z), 10)
	}
	if p.srcW > 0 {
		// The source rectangle, which is how the same upload is shown in
		// pieces. x,y,w,h are the image's own pixels, not the screen's.
		if p.srcX > 0 {
			b = append(b, ",x="...)
			b = strconv.AppendInt(b, int64(p.srcX), 10)
		}
		if p.srcY > 0 {
			b = append(b, ",y="...)
			b = strconv.AppendInt(b, int64(p.srcY), 10)
		}
		b = append(b, ",w="...)
		b = strconv.AppendInt(b, int64(p.srcW), 10)
		b = append(b, ",h="...)
		b = strconv.AppendInt(b, int64(p.srcH), 10)
	}
	return append(b, "\x1B\\"...)
}

func appendDeletePlacement(b []byte, id uint64, p placementKey) []byte {
	b = append(b, "\x1B_Ga=d,d=i,i="...)
	b = strconv.AppendUint(b, id, 10)
	b = append(b, ",p="...)
	b = strconv.AppendUint(b, uint64(p.pid()), 10)
	b = append(b, ",q=2"...)
	return append(b, "\x1B\\"...)
}

// Destroy deletes this image from memory
func (k *KittyImage) Destroy() {
	k.vx.writeControlString(fmt.Sprintf("\x1B_Ga=d,d=I,i=%d,q=2\x1B\\", k.id))
}

func (k *KittyImage) CellSize() (w int, h int) {
	return k.w, k.h
}

func (k *KittyImage) cellSizeChanged() bool {
	cellPixW, cellPixH := k.vx.cellPixelSize()
	return k.cellPixW != cellPixW || k.cellPixH != cellPixH
}

// Resizes the image to fit within the wxh area. The image will not be
// upscaled, nor will it's aspect ratio be changed. Resizing will be done in a
// separate goroutine. A [Redraw] event will be posted when complete
func (k *KittyImage) Resize(w int, h int) {
	// Resize the image
	cellPixW, cellPixH := k.vx.cellPixelSize()
	if k.reqW == w && k.reqH == h && k.cellPixW == cellPixW && k.cellPixH == cellPixH && k.buf.Len() == 0 && atomicLoad(&k.uploaded) {
		return
	}
	k.reqW = w
	k.reqH = h
	k.reqPW = 0
	k.reqPH = 0
	k.cellPixW = cellPixW
	k.cellPixH = cellPixH
	img := resizeImage(k.img, w, h, cellPixW, cellPixH)

	// Reupload the image
	max := img.Bounds().Max
	k.w = max.X / cellPixW
	if max.X%cellPixW != 0 {
		k.w += 1
	}
	k.h = max.Y / cellPixH
	if max.Y%cellPixH != 0 {
		k.h += 1
	}
	k.pw = max.X
	k.ph = max.Y

	k.upload(img)
}

// SetOffset sets the pixel offset within the first cell at which the
// image is placed (the kitty graphics protocol X/Y placement keys).
// Offsets must be non-negative and smaller than the cell size; values
// are clamped at zero. Takes effect on the next Draw.
func (k *KittyImage) SetOffset(x int, y int) {
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	k.xOff = x
	k.yOff = y
}

// SetZIndex sets the kitty z index for placements made after it. A negative z
// draws the image under the terminal's text, which is what lets an application
// paint chrome behind real cells; below -1073741824 it goes under the cell
// background too. The default, 0, draws over text.
//
// Takes effect on the next Draw.
func (k *KittyImage) SetZIndex(z int32) {
	k.z = z
}

// SetSourceRect limits placements to a rectangle of the image, in the image's
// own pixels. A zero width means the whole image, which is the default.
//
// This is how one upload is shown in pieces: a surface clipped by a pane edge
// or covered by a panel is the same image placed at a different source
// rectangle, not a second image of the visible part.
//
// Takes effect on the next Draw.
func (k *KittyImage) SetSourceRect(x, y, w, h int) {
	if w < 0 || h < 0 {
		w, h = 0, 0
	}
	k.srcX, k.srcY, k.srcW, k.srcH = x, y, w, h
}

// PixelSize returns the dimensions of the encoded image in pixels.
func (k *KittyImage) PixelSize() (w int, h int) {
	return k.pw, k.ph
}

// ResizePixels resizes the image to fit within a w x h pixel box,
// preserving aspect ratio and upscaling if needed. Unlike Resize, the
// encoded image is exactly the scaled bitmap: no cell rounding is
// applied to it, so PixelSize afterwards reports the true footprint
// (for pixel-precise placement together with SetOffset). Resizing is
// done in a separate goroutine; a [Redraw] event is posted when
// complete.
func (k *KittyImage) ResizePixels(w int, h int) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	cellPixW, cellPixH := k.vx.cellPixelSize()
	if k.reqPW == w && k.reqPH == h && k.cellPixW == cellPixW && k.cellPixH == cellPixH && k.buf.Len() == 0 && atomicLoad(&k.uploaded) {
		return
	}
	k.reqPW = w
	k.reqPH = h
	k.reqW = 0
	k.reqH = 0
	k.cellPixW = cellPixW
	k.cellPixH = cellPixH

	bounds := k.img.Bounds()
	sfX := float64(w) / float64(bounds.Dx())
	sfY := float64(h) / float64(bounds.Dy())
	sf := sfX
	if sfY < sfX {
		sf = sfY
	}
	nw := int(float64(bounds.Dx()) * sf)
	nh := int(float64(bounds.Dy()) * sf)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}

	var img image.Image = k.img
	if nw != bounds.Dx() || nh != bounds.Dy() {
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		scaleImage(dst, k.img)
		img = dst
	}

	k.pw = nw
	k.ph = nh
	if cellPixW > 0 {
		k.w = (nw + cellPixW - 1) / cellPixW
	} else {
		k.w = 1
	}
	if cellPixH > 0 {
		k.h = (nh + cellPixH - 1) / cellPixH
	} else {
		k.h = 1
	}

	k.upload(img)
}

// upload stages a resampled image for transmission. Shared memory takes the
// pixels as they are, so there is nothing to encode and nothing to wait for;
// without it the png path still has to run on a goroutine.
func (k *KittyImage) upload(img image.Image) {
	if !k.vx.caps.shmGraphics {
		k.encode(img)
		return
	}
	k.raw = straightRGBA(img)
	k.buf.Reset()
	atomicStore(&k.uploaded, false)
}

// straightRGBA returns img as the un-premultiplied rgba kitty's f=32 wants.
// Resampling happens in premultiplied [image.RGBA], which is the only way to
// avoid fringing at an icon's edges, so this is the last step rather than the
// format the scaler works in.
func straightRGBA(img image.Image) []byte {
	b := img.Bounds()
	if n, ok := img.(*image.NRGBA); ok && n.Stride == 4*b.Dx() && b.Min == (image.Point{}) {
		return n.Pix
	}
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	xdraw.Draw(dst, dst.Bounds(), img, b.Min, xdraw.Src)
	return dst.Pix
}

// encode re-encodes img for upload on a background goroutine and posts
// a [Redraw] when the image is ready to draw.
func (k *KittyImage) encode(img image.Image) {
	k.raw = nil
	atomicStore(&k.encoding, true)
	go func() {
		defer atomicStore(&k.encoding, false)
		// Encode it to base64
		buf := bytes.NewBuffer(nil)
		wc := base64.NewEncoder(base64.StdEncoding, buf)
		err := png.Encode(wc, img)
		if err != nil {
			log.Error("couldn't encode kitty image: %v", err)
			return
		}
		_ = wc.Close()
		b := make([]byte, 4096)
		atomicStore(&k.uploaded, false)
		for buf.Len() > 0 {
			n, err := buf.Read(b)
			if err == io.EOF {
				break
			}
			m := 1
			if buf.Len() == 0 {
				m = 0
			}
			fmt.Fprintf(k.buf, "\x1B_Gf=100,q=1,i=%d,m=%d;%s\x1B\\", k.id, m, string(b[:n]))
		}
		k.vx.PostEventBlocking(Redraw{})
	}()
}

// writeRaw uploads the image as f=32 straight rgba. Shared memory costs one
// short escape and no encoding at all; without it the pixels still beat a png,
// deflated so the terminal is not made to read 64k of base64 for a line of
// text.
func (k *KittyImage) writeRaw(w io.Writer) {
	if k.vx.caps.shmGraphics {
		if name, err := newShmObject(k.raw); err == nil {
			_, _ = fmt.Fprintf(w, "\x1B_Ga=t,f=32,q=1,t=s,s=%d,v=%d,i=%d;%s\x1B\\",
				k.pw, k.ph, k.id, base64.StdEncoding.EncodeToString([]byte(name)))
			return
		}
		log.Warn("shared memory graphics failed, falling back to inline transmission")
	}

	buf := bytes.NewBuffer(nil)
	enc := base64.NewEncoder(base64.StdEncoding, buf)
	zw := zlib.NewWriter(enc)
	_, _ = zw.Write(k.raw)
	_ = zw.Close()
	_ = enc.Close()

	chunk := make([]byte, 4096)
	first := true
	for buf.Len() > 0 {
		n, err := buf.Read(chunk)
		if err == io.EOF {
			break
		}
		m := 1
		if buf.Len() == 0 {
			m = 0
		}
		if first {
			_, _ = fmt.Fprintf(w, "\x1B_Ga=t,f=32,q=1,o=z,s=%d,v=%d,i=%d,m=%d;%s\x1B\\",
				k.pw, k.ph, k.id, m, chunk[:n])
			first = false
			continue
		}
		_, _ = fmt.Fprintf(w, "\x1B_Gi=%d,m=%d;%s\x1B\\", k.id, m, chunk[:n])
	}
}

type Sixel struct {
	vx       *Vaxis
	img      image.Image
	buf      *bytes.Buffer
	id       uint64
	w        int
	h        int
	reqW     int
	reqH     int
	cellPixW int
	cellPixH int
	encoding int32
}

// Draw draws the [Image] to the [Window]. The image will not be drawn
// if it is larger than the window
func (s *Sixel) Draw(win Window) {
	if atomicLoad(&s.encoding) {
		return
	}
	if s.reqW != 0 && s.reqH != 0 && s.cellSizeChanged() {
		s.Resize(s.reqW, s.reqH)
		return
	}
	if s.buf.Len() == 0 {
		return
	}
	w, h := win.Size()
	if s.w > w || s.h > h {
		return
	}
	for y := 0; y < s.h; y += 1 {
		for x := 0; x < s.w; x += 1 {
			win.SetCell(x, y, Cell{
				sixel: true,
			})
		}
	}
	col, row := win.Origin()
	log.Trace("placing sixel image at cell %d,%d", col, row)
	// A sixel redraws by re-marking the window's cells, so unlike a kitty
	// image it cannot place itself from the key alone.
	s.vx.place(placementKey{
		col: col,
		row: row,
		id:  s.id,
		w:   s.w,
		h:   s.h,
	}, &sixelPlacement{s: s, win: win})
}

// sixelPlacement is a [Sixel] bound to the window it was drawn into.
type sixelPlacement struct {
	s   *Sixel
	win Window
}

func (sp *sixelPlacement) writePlacement(w io.Writer, _ placementKey) {
	// Also need to set sixel value in here for Refresh cycles
	for y := 0; y < sp.s.h; y += 1 {
		for x := 0; x < sp.s.w; x += 1 {
			sp.win.SetCell(x, y, Cell{
				sixel: true,
			})
		}
	}
	_, _ = w.Write(sp.s.buf.Bytes())
}

func (sp *sixelPlacement) deletePlacement(w io.Writer, p placementKey) {
	for y := 0; y < p.h; y += 1 {
		_, _ = fmt.Fprintf(w, "\x1b[%d;%dH%*s", p.row+y+1, p.col+1, p.w, "")
	}
}

// Destroy removes an image from memory. Call when done with this image
func (s *Sixel) Destroy() {
	s.buf.Reset()
}

// Resizes the image to fit within the wxh area. The image will not be
// upscaled, nor will it's aspect ratio be changed. Resize will be done in a
// separate gorotuine. A Redraw event will be posted when complete
func (s *Sixel) Resize(w int, h int) {
	cellPixW, cellPixH := s.vx.cellPixelSize()
	if s.reqW == w && s.reqH == h && s.cellPixW == cellPixW && s.cellPixH == cellPixH && s.buf.Len() != 0 {
		return
	}
	s.reqW = w
	s.reqH = h
	s.cellPixW = cellPixW
	s.cellPixH = cellPixH
	atomicStore(&s.encoding, true)
	go func() {
		defer atomicStore(&s.encoding, false)
		// Resize the image
		img := resizeImage(s.img, w, h, cellPixW, cellPixH)
		max := img.Bounds().Max
		s.w = max.X / cellPixW
		if max.X%cellPixW != 0 {
			s.w += 1
		}
		s.h = max.Y / cellPixH
		if max.Y%cellPixH != 0 {
			s.h += 1
		}
		// Re-encode the image
		s.buf.Reset()
		var paletted image.Image
		if p, ok := img.(*image.Paletted); ok && len(p.Palette) < 255 {
			// fast-path for paletted images: pass through to sixel
			paletted = p
		} else {
			paletted = octreequant.Paletted(img, 254)
		}
		err := sixel.NewEncoder(s.buf).Encode(paletted)
		if err != nil {
			log.Error("couldn't encode sixel: %v", err)
			return
		}

		// Foot requires that we set the P2 parameter = 1 in order to
		// enable transparency. This doesn't seem to affect other sixel
		// based terminals
		b := s.buf.Bytes()
		if len(b) > 4 {
			b[4] = 0x31
		}

		s.vx.PostEventBlocking(Redraw{})
	}()
}

// CellSize is the current cell size of the encoded image
func (s *Sixel) CellSize() (w int, h int) {
	if atomicLoad(&s.encoding) {
		return
	}
	return s.w, s.h
}

func (s *Sixel) cellSizeChanged() bool {
	cellPixW, cellPixH := s.vx.cellPixelSize()
	return s.cellPixW != cellPixW || s.cellPixH != cellPixH
}

func (vx *Vaxis) NewSixel(img image.Image) *Sixel {
	log.Trace("new sixel image")
	s := &Sixel{
		vx:  vx,
		img: img,
		id:  vx.nextGraphicID(),
		buf: bytes.NewBuffer(nil),
	}
	return s
}

// placementKey is everything that makes two placements the same placement:
// the same image, at the same size, in the same place. Comparable, so a frame
// is diffed by map lookup rather than by comparing every old placement
// against every new one.
type placementKey struct {
	col  int
	row  int
	id   uint64
	w    int
	h    int
	xOff int
	yOff int
	// z is part of the key because the frame diff skips a placement whose key
	// is already placed. A z that changed without the key changing would never
	// reach the terminal.
	z int32
	// The source rectangle, for the same reason: showing a different part of
	// the same image at the same cell is a different placement.
	srcX, srcY, srcW, srcH int
}

// placer is whatever a placement belongs to. Writing and deleting are methods
// on the image rather than closures built per placement, so a frame that
// places ten tray icons allocates nothing.
type placer interface {
	writePlacement(w io.Writer, p placementKey)
	deletePlacement(w io.Writer, p placementKey)
}

// pid packs a placement's cell position into the kitty placement id: the high
// 16 bits are the column, the low 16 the row.
func (p placementKey) pid() uint {
	return uint(p.col)<<16 | uint(p.row)
}

// Resizes an image to fit within the provided rectangle (as cells). If the
// image already fits, it won't be resized
func resizeImage(img image.Image, w int, h int, cellPixW int, cellPixH int) image.Image {
	wPix := img.Bounds().Max.X
	hPix := img.Bounds().Max.Y
	// Looks complicated but we're just calculating the size of the
	// image in cells, and rounding up since we will always take
	// over any cell we bleed into.
	columns := wPix / cellPixW
	if wPix%cellPixW != 0 {
		columns += 1
	}
	lines := hPix / cellPixH
	if hPix%cellPixH != 0 {
		lines += 1
	}
	log.Debug("resizing image from (%d x %d) to (%d x %d)", columns, lines, w, h)
	if columns <= w && lines <= h {
		return img
	}
	// calculate scale factors
	sfX := float64(w) / float64(columns)
	sfY := float64(h) / float64(lines)
	newPixelWidth := wPix
	newPixelHeight := hPix
	switch {
	case sfX == sfY:
		// no-op
	case sfX < sfY:
		// Width is farther off, so set our new width to w and scale h
		// appropriately
		newPixelWidth = int(sfX * float64(wPix))
		newPixelHeight = int(sfX * float64(hPix))
	case sfX > sfY:
		newPixelWidth = int(sfY * float64(wPix))
		newPixelHeight = int(sfY * float64(hPix))
	}
	dst := image.NewRGBA(image.Rect(0, 0, newPixelWidth, newPixelHeight))
	scaleImage(dst, img)
	return dst
}

// scaleImage resamples src into dst with a high-quality filter
// (Catmull-Rom). Nearest-neighbor aliases badly when shrinking images to
// terminal-cell sizes; this is used for every scaled graphic.
func scaleImage(dst *image.RGBA, src image.Image) {
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
}

// FullBlockImage is an image composed of 0x20 characters. This is the most
// primitive graphics protocol
type FullBlockImage struct {
	vx     *Vaxis
	img    image.Image
	cells  []Color
	width  int
	height int
}

func (vx *Vaxis) NewFullBlockImage(img image.Image) *FullBlockImage {
	log.Trace("new full block image")
	fb := &FullBlockImage{
		vx:  vx,
		img: img,
	}
	return fb
}

func (fb *FullBlockImage) Draw(win Window) {
	col, row := win.Origin()
	log.Trace("placing full block image at cell %d,%d", col, row)
	for i, cell := range fb.cells {
		y := i / fb.width
		x := i - (y * fb.width)
		win.SetCell(x, y, Cell{
			Character: Character{
				Grapheme: " ",
				Width:    1,
			},
			Style: Style{
				Background: cell,
			},
		})
	}
}

// Resize resizes and re-encodes an image
func (fb *FullBlockImage) Resize(w int, h int) {
	// FullBlockImage gets resized with a cell geometry of 1x2 pixels. We
	// will then average the vertical two pixels to make a single color ' '
	// character
	img := resizeImage(fb.img, w, h, 1, 2)

	// Store the actual width and height of the resized image
	fb.width = img.Bounds().Max.X
	h = img.Bounds().Max.Y
	if h%2 != 0 {
		h += 1
	}
	fb.height = h / 2
	// The image will be made into an array of cells, each cell will capture
	// 1x2 pixels
	fb.cells = make([]Color, (fb.height * fb.width))
	for i := range fb.cells {
		y := i / fb.width
		x := i - (y * fb.width)
		y *= 2

		top := img.At(x, y)
		bot := img.At(x, y+1)
		r, g, b, a := averageColor(top, bot)
		switch {
		// TODO: What is the right value for alpha that we should set
		// the background color = 0??
		case a < 50:
			fb.cells[i] = 0
		default:
			fb.cells[i] = RGBColor(r, g, b)
		}
	}
}

func (fb *FullBlockImage) Destroy() {
	fb.cells = []Color{}
}

func (fb *FullBlockImage) CellSize() (int, int) {
	return fb.width, fb.height
}

func toRGB(c color.Color) (uint8, uint8, uint8, uint8) {
	pr, pg, pb, pa := c.RGBA()
	var r, g, b, a uint8
	switch pa {
	case 0:
		r = uint8(pr)
		g = uint8(pg)
		b = uint8(pb)
	default:
		r = uint8((pr * 255) / pa)
		g = uint8((pg * 255) / pa)
		b = uint8((pb * 255) / pa)
		a = uint8(pa >> 8)
	}
	return r, g, b, a
}

// averageColor computes the average color from all inputs and returns it's rgb
// value
func averageColor(c color.Color, colors ...color.Color) (uint8, uint8, uint8, uint8) {
	var r, g, b, a int
	colors = append(colors, c)
	for _, col := range colors {
		rA, gA, bA, aA := toRGB(col)
		r += int(rA)
		g += int(gA)
		b += int(bA)
		a += int(aA)
	}
	n := len(colors)
	return uint8(r / n), uint8(g / n), uint8(b / n), uint8(a / n)
}

// HalfBlockImage is an image composed of half block characters.
type HalfBlockImage struct {
	vx     *Vaxis
	img    image.Image
	cells  []Cell
	width  int
	height int
}

func (vx *Vaxis) NewHalfBlockImage(img image.Image) *HalfBlockImage {
	log.Trace("new half block image")
	hb := &HalfBlockImage{
		vx:  vx,
		img: img,
	}
	return hb
}

func (hb *HalfBlockImage) Draw(win Window) {
	col, row := win.Origin()
	log.Trace("placing half block image at cell %d,%d", col, row)
	for i, cell := range hb.cells {
		y := i / hb.width
		x := i - (y * hb.width)
		win.SetCell(x, y, cell)
	}
}

// Resize resizes and re-encodes an image
func (hb *HalfBlockImage) Resize(w int, h int) {
	// HalfBlockImage gets resized with a cell geometry of 1x2 pixels.
	img := resizeImage(hb.img, w, h, 1, 2)

	// Store the actual width and height of the resized image
	hb.width = img.Bounds().Max.X
	h = img.Bounds().Max.Y
	if h%2 != 0 {
		h += 1
	}
	hb.height = h / 2
	// The image will be made into an array of cells, each cell will capture
	// 1x2 pixels
	hb.cells = make([]Cell, (hb.height * hb.width))
	for i := range hb.cells {
		y := i / hb.width
		x := i - (y * hb.width)
		y *= 2

		tr, tg, tb, ta := toRGB(img.At(x, y))
		br, bg, bb, ba := toRGB(img.At(x, y+1))
		// Figure out if one of the alpha channels is transparent
		// "enough"
		switch {
		case ta < transparentEnough && ba < transparentEnough:
			// Use a transparent space
			hb.cells[i] = Cell{
				Character: Character{
					Grapheme: " ",
					Width:    1,
				},
			}
		case ta < transparentEnough:
			// Top is transparent. Use a lower block
			hb.cells[i] = Cell{
				Character: Character{
					Grapheme: "▄",
					Width:    1,
				},
				Style: Style{
					Foreground: RGBColor(br, bg, bb),
				},
			}
		case ba < transparentEnough:
			// Bottom is transparent. Use an upper block
			hb.cells[i] = Cell{
				Character: Character{
					Grapheme: "▀",
					Width:    1,
				},
				Style: Style{
					Foreground: RGBColor(tr, tg, tb),
				},
			}
		default:
			// Neither is transparent. Use an upper block
			hb.cells[i] = Cell{
				Character: Character{
					Grapheme: "▀",
					Width:    1,
				},
				Style: Style{
					Foreground: RGBColor(tr, tg, tb),
					Background: RGBColor(br, bg, bb),
				},
			}
		}
	}
}

func (hb *HalfBlockImage) Destroy() {
	hb.cells = []Cell{}
}

func (hb *HalfBlockImage) CellSize() (int, int) {
	return hb.width, hb.height
}
