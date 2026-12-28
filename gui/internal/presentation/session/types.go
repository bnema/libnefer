package session

// Plane is one DMA-BUF plane. FD stays owned by the Target.
type Plane struct {
	FD     int
	Offset uint32
	Stride uint32
}

// Timeline is a DRM syncobj timeline the transport must import. FD stays owned
// by the Target and is valid only when the Output says the timeline is new.
type Timeline struct {
	ID uint64
	FD int
}

// Retired names a buffer the transport must stop watching and destroy before
// the next Draw. ReleaseFD closes at that Draw.
type Retired struct {
	Buffer    uint64
	ReleaseFD int
}

// Output describes one presented frame in physical pixels. Slices are reused;
// they are valid until the next Draw.
type Output struct {
	Buffer       uint64
	NewBuffer    bool // import Planes as a new wl_buffer
	Retired      []Retired
	Width        int32
	Height       int32
	FourCC       uint32
	Modifier     uint64
	Planes       [4]Plane
	PlaneCount   int
	Acquire      Timeline // ID 0; FD always valid (persistent)
	Release      Timeline // ID is the buffer; FD valid only with NewTimelines
	NewTimelines bool
	AcquirePoint uint64
	ReleasePoint uint64
	ReleaseFD    int // eventfd readable when ReleasePoint signals; stable per buffer
	List         DrawList
}

// DrawList is the frame of a draw-list Renderer: quads for a GPU device of the
// application. A Renderer which presents DMA-BUFs leaves it zero.
type DrawList struct {
	Instances []byte // Count instances of the draw shaders
	Count     int
	Uploads   []AtlasUpload // to apply, in order, before the draw
}

// AtlasUpload replaces a rectangle of one layer of the glyph atlas, of one byte
// per texel.
type AtlasUpload struct {
	Layer, X, Y, Width, Height int
	Pixels                     []byte // Width*Height bytes, rows from the top
}
