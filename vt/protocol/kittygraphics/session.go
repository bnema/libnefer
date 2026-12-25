package kittygraphics

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image/color"
	"image/png"
	"io"
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"

	"bnema.dev/libnefer/vt/graphics"
)

type placementKey struct {
	imageID     uint64
	placementID uint64
	// implicit marks an id chosen by the session for a placement without p=.
	// Such a placement is never addressed by a client's p=.
	implicit bool
}

type placementOrigin struct {
	x, y uint64
	set  bool
	// cellW and cellH are the cell size in pixels, or zero when unknown.
	cellW, cellH int64
}

type upload struct {
	controls Controls
	imageID  uint64
	payload  []byte
	chunks   uint64
	display  bool
	origin   placementOrigin
}

// MutationKind describes a scene mutation performed by a session.
type MutationKind uint8

const (
	MutationUpload MutationKind = iota + 1
	MutationPlacement
	MutationDeleteImage
	MutationDeletePlacement
	// MutationClear reports that a delete of all images left none.
	MutationClear
	// MutationDeletePlacements reports removed placements. After d=A, which
	// left some image behind, image data may have been freed too.
	MutationDeletePlacements
)

// Mutation records the stable protocol and opaque scene IDs involved in one
// accepted command.
type Mutation struct {
	Kind             MutationKind
	ImageID          uint64
	ChildID          uint64
	AssetID          graphics.AssetID
	PlacementID      uint64
	ScenePlacementID graphics.PlacementID
}

// Result contains all output from one or more commands in a Feed call.
type Result struct {
	Events    []Event
	Responses [][]byte
	Mutations []Mutation
}

// Bytes returns response bytes in stable command order. The returned slice is
// newly allocated and may be modified by the caller.
func (r Result) Bytes() []byte {
	var n int
	for _, response := range r.Responses {
		n += len(response)
	}
	out := make([]byte, 0, n)
	for _, response := range r.Responses {
		out = append(out, response...)
	}
	return out
}

// Response is the wire representation of a stable Kitty response.
type Response struct {
	ImageID uint64
	OK      bool
	Code    string
	Bytes   []byte
}

const responsePrefix = "\x1b_G"
const responseSuffix = "\x1b\\"

// MakeResponse constructs the canonical Kitty response used by Session.
func MakeResponse(imageID uint64, code string) []byte {
	if code == "" {
		code = "OK"
	}
	return []byte(responsePrefix + "i=" + strconv.FormatUint(imageID, 10) + ";" + code + responseSuffix)
}

// Feed parses and applies arbitrary bytes. Ordinary text is returned as
// EventText; it is never interpreted, discarded, or passed through graphics
// scene mutation. A malformed command is reported after all complete events
// in the same input have been handled.
func (s *Session) Feed(data []byte) (Result, error) {
	if s == nil {
		return Result{}, ErrNoScene
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result Result
	for _, event := range s.parser.Feed(data) {
		result.Events = append(result.Events, event)
		if event.Kind == EventError {
			s.upload = nil
			// The parser keeps the controls of a command it wants answered.
			if event.Command.Controls != (Controls{}) {
				responses, _, _ := s.apply(event.Command)
				result.Responses = append(result.Responses, responses...)
			}
			continue
		}
		if event.Kind != EventCommand {
			continue
		}
		responses, mutation, err := s.apply(event.Command)
		if len(responses) != 0 {
			result.Responses = append(result.Responses, responses...)
		}
		if mutation != nil {
			result.Mutations = append(result.Mutations, *mutation)
		}
		if err != nil {
			// Keep the error attached to the event as well as returning it
			// below. This makes mixed text/graphics feeds inspectable without
			// requiring callers to reconstruct command order.
			result.Events[len(result.Events)-1].Kind = EventError
			result.Events[len(result.Events)-1].Err = err
		}
	}
	var first error
	for _, event := range result.Events {
		if event.Kind == EventError && event.Err != nil {
			first = event.Err
			break
		}
	}
	return result, first
}

// Write is an adapter-oriented alias for Feed.
func (s *Session) Write(data []byte) (Result, error) { return s.Feed(data) }

// Handle is an adapter-oriented alias for Feed.
func (s *Session) Handle(data []byte) (Result, error) { return s.Feed(data) }

// Finish flushes an incomplete parser sequence. It never mutates the scene.
func (s *Session) Finish() (Result, error) {
	if s == nil {
		return Result{}, ErrNoScene
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	result := Result{Events: s.parser.Finish()}
	s.upload = nil
	if len(result.Events) != 0 {
		return result, result.Events[0].Err
	}
	return result, nil
}

// Process applies one already parsed command. It is useful for callers that
// have their own stream framing but want this package's strict adapter.
//
// Process never retains command.Payload (or the APC bytes it was parsed from)
// beyond the call: whatever must outlive it, such as a pending chunked upload
// or a committed asset, is copied or freshly decoded. Callers may therefore pass
// a command from ParseAPCBorrowed and reuse or overwrite the underlying bytes
// as soon as Process returns.
func (s *Session) Process(command Command) (Result, error) {
	if s == nil {
		return Result{}, ErrNoScene
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	responses, mutation, err := s.apply(command)
	result := Result{Responses: responses}
	if mutation != nil {
		result.Mutations = []Mutation{*mutation}
	}
	return result, err
}

// SetPendingPlacement supplies the cursor-relative pixel origin for the next
// placement. The origin is adapter context, not a Kitty control field: Kitty
// X/Y remain pixel offsets within the cursor cell.
func (s *Session) SetPendingPlacement(x, y uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.origin.x, s.origin.y, s.origin.set = x, y, true
	if s.upload != nil {
		s.upload.origin = s.origin
	}
}

// SetCellPixels supplies the terminal cell size in pixels. It is used to keep
// the aspect ratio when a placement gives only one of c/r. Non-positive values
// mean the size is unknown and a default 1:2 (width:height) cell is assumed.
func (s *Session) SetCellPixels(width, height int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if width <= 0 || height <= 0 {
		width, height = 0, 0
	}
	s.origin.cellW, s.origin.cellH = int64(width), int64(height)
	if s.upload != nil {
		s.upload.origin = s.origin
	}
}

// HasPendingUpload reports whether a chunked image upload has begun and not
// ended: a command with m=1 was accepted and its last chunk has not arrived,
// nor has the upload failed or been aborted.
func (s *Session) HasPendingUpload() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.upload != nil
}

// AbortPendingUpload discards an in-flight chunked upload without changing
// committed images or placements. Screen-level full clears use it to ensure a
// continuation arriving after the clear cannot publish stale graphics.
func (s *Session) AbortPendingUpload() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upload = nil
}

func isBudgetError(err error) bool {
	return errorsIs(err, graphics.ErrTooManyAssets) ||
		errorsIs(err, graphics.ErrEncodedBudget) ||
		errorsIs(err, graphics.ErrDecodedPixelBudget)
}

// evictForBudget frees images which are not on screen until a new asset fits
// within both session and scene limits. It takes, oldest first, the assets
// without a placement, then those whose placements are all above the screen,
// then the last upload still awaiting its placement. Assets on screen are never
// evicted, and if eviction cannot satisfy the budget, nothing is removed.
func (s *Session) evictForBudget(needAssets, needBytes, needPixels uint64, exclude graphics.AssetID) bool {
	if s.scene == nil {
		return false
	}
	sceneLimits := s.scene.Limits()
	maxAssets := sceneLimits.MaxAssets
	if s.limits.MaxImages < maxAssets {
		maxAssets = s.limits.MaxImages
	}
	if needBytes > sceneLimits.MaxEncodedBytesPerAsset || needBytes > sceneLimits.MaxEncodedBytes ||
		needPixels > sceneLimits.MaxDecodedPixelsPerAsset || needPixels > sceneLimits.MaxDecodedPixels ||
		needAssets > maxAssets {
		return false
	}

	snapshot := s.scene.Snapshot()
	usage := snapshot.Usage()
	if exclude.Valid() {
		if replaced, ok := snapshot.Asset(exclude); ok {
			usage.Assets--
			usage.EncodedBytes -= replaced.EncodedSize()
			usage.DecodedPixels -= replaced.DecodedPixels()
		}
	}
	fits := func(u graphics.Usage) bool {
		return u.Assets+needAssets <= maxAssets &&
			u.EncodedBytes+needBytes <= sceneLimits.MaxEncodedBytes &&
			u.DecodedPixels+needPixels <= sceneLimits.MaxDecodedPixels
	}
	if fits(usage) {
		return true
	}

	// An asset with a placement is listed, as true when one is on screen.
	onScreen := make(map[graphics.AssetID]bool)
	placements, own := s.scenePlacements(snapshot)
	for _, placement := range placements {
		aid := placement.AssetID()
		onScreen[aid] = onScreen[aid] || reachesScreen(placement)
	}

	assets := snapshot.Assets() // oldest-first by AssetID
	victims := make(map[graphics.AssetID]bool)
	sim := usage
	// The pass which may take an asset: nobody can see one without a placement,
	// while one in scrollback can still be scrolled to.
	const passUnplaced, passScrollback, passAwaiting = 0, 1, 2
	for pass := passUnplaced; pass <= passAwaiting; pass++ {
		for _, asset := range assets {
			if fits(sim) {
				break
			}
			aid := asset.ID()
			visible, placed := onScreen[aid]
			if aid == exclude || visible {
				continue
			}
			class := passUnplaced
			switch {
			case placed:
				class = passScrollback
			case aid == s.awaiting:
				class = passAwaiting
			}
			if class != pass {
				continue
			}
			victims[aid] = true
			sim.Assets--
			sim.EncodedBytes -= asset.EncodedSize()
			sim.DecodedPixels -= asset.DecodedPixels()
		}
	}
	if !fits(sim) {
		return false
	}
	of := func(placement graphics.PlacementView) bool { return victims[placement.AssetID()] }
	return s.removeFromScene(placements, own, of, victims) == nil
}

// scenePlacements lists the placements of snapshot, in no particular order. When,
// as usual, all are the session's own, it looks them up one by one, which spares
// the sort of Snapshot.Placements, and reports that every key names one of them.
func (s *Session) scenePlacements(snapshot *graphics.Snapshot) (placements []graphics.PlacementView, own bool) {
	if uint64(len(s.placements)) != snapshot.Usage().Placements {
		return snapshot.Placements(), false
	}
	placements = make([]graphics.PlacementView, 0, len(s.placements))
	for _, id := range s.placements {
		placement, ok := snapshot.Placement(id)
		if !ok {
			return snapshot.Placements(), false
		}
		placements = append(placements, placement)
	}
	return placements, true
}

// removeFromScene removes, in one generation, the placements which remove
// selects among all those of the scene, then the assets in gone, which no other
// one may show. It drops every mapping to what is no longer there. own is as
// scenePlacements reports it.
func (s *Session) removeFromScene(placements []graphics.PlacementView, own bool, remove func(graphics.PlacementView) bool, gone map[graphics.AssetID]bool) error {
	var operations []graphics.Operation
	removed := make(map[graphics.PlacementID]bool)
	for _, placement := range placements {
		if remove(placement) {
			removed[placement.ID()] = true
			operations = append(operations, graphics.Operation{Kind: graphics.OperationRemovePlacement, PlacementID: placement.ID()})
		}
	}
	for asset := range gone {
		operations = append(operations, graphics.Operation{Kind: graphics.OperationRemoveAsset, Asset: asset})
	}
	if err := s.scene.ApplyOperations(operations); err != nil {
		return err
	}
	switch {
	case !own:
		// Keys whose placement is not among those left.
		kept := make(map[graphics.PlacementID]bool, len(placements))
		for _, placement := range placements {
			kept[placement.ID()] = !removed[placement.ID()]
		}
		maps.DeleteFunc(s.placements, func(_ placementKey, id graphics.PlacementID) bool { return !kept[id] })
	case len(removed) != 0:
		maps.DeleteFunc(s.placements, func(_ placementKey, id graphics.PlacementID) bool { return removed[id] })
	}
	s.forgetAssets(gone)
	return nil
}

func (s *Session) apply(command Command) ([][]byte, *Mutation, error) {
	c := command.Controls
	action := c.Action
	if !c.HasAction {
		action = ActionTransmit
	}
	if c.HasImageID && c.HasImageNumber {
		// Answered whatever the action, a delete included.
		reply := c
		reply.HasAction = false
		return s.failure(reply, c.ImageID, ErrInvalidCommand)
	}
	if c.HasFormat && !c.Format.Valid() {
		return s.failure(c, controlsImageID(c), ErrInvalidCommand)
	}
	if c.HasCompression && c.Compression != CompressionZlib {
		return s.failure(c, controlsImageID(c), ErrUnsupported)
	}
	if c.HasTransmission && c.Transmission != TransmissionDirect {
		return s.failure(c, controlsImageID(c), ErrUnsupported)
	}
	if action == ActionDelete {
		s.upload = nil
	} else if s.upload != nil && action != ActionTransmit && action != ActionTransmitDisplay {
		return s.failure(c, controlsImageID(c), ErrInterleavedUpload)
	}
	switch action {
	case ActionTransmit, ActionTransmitDisplay:
		return s.transmit(command, action == ActionTransmitDisplay)
	case ActionPut:
		if len(command.Payload) != 0 {
			return s.failure(c, controlsImageID(c), ErrInvalidCommand)
		}
		return s.put(c)
	case ActionQuery:
		return s.query(command)
	case ActionDelete:
		if len(command.Payload) != 0 {
			return s.failure(c, controlsImageID(c), ErrInvalidCommand)
		}
		return s.delete(c)
	case ActionFrame, ActionCompose:
		return s.failure(c, controlsImageID(c), ErrUnsupported)
	default:
		return s.failure(c, controlsImageID(c), ErrUnknownAction)
	}
}

func (s *Session) transmit(command Command, display bool) ([][]byte, *Mutation, error) {
	c := command.Controls
	imageID := c.ImageID
	if !c.HasImageID || imageID == 0 {
		imageID = 0
		if c.HasImageNumber {
			imageID = s.nextImageID()
		}
	}
	if s.upload != nil {
		if !continuationControlsAllowed(c, s.upload.controls) {
			return s.failure(c, responseImageID(c), ErrInterleavedUpload)
		}
		if c.HasImageID && c.ImageID != s.upload.imageID {
			return s.failure(c, c.ImageID, ErrInterleavedUpload)
		}
		if c.HasImageNumber && (!s.upload.controls.HasImageNumber || c.ImageNumber != s.upload.controls.ImageNumber) {
			return s.failure(c, responseImageID(c), ErrInterleavedUpload)
		}
		imageID = s.upload.imageID
		if s.upload.chunks >= s.limits.MaxChunks {
			return s.abortUpload(mergeControls(s.upload.controls, c), imageID, ErrTooManyChunks)
		}
		if uint64(len(s.upload.payload))+uint64(len(command.Payload)) > s.limits.MaxUploadBytes {
			return s.abortUpload(mergeControls(s.upload.controls, c), imageID, ErrPayloadTooLarge)
		}
		s.upload.payload = append(s.upload.payload, command.Payload...)
		s.upload.chunks++
		s.upload.controls = mergeControls(s.upload.controls, c)
		if c.HasMore && c.More == 1 {
			return nil, nil, nil
		}
		complete := *s.upload
		s.upload = nil
		complete.controls = mergeControls(complete.controls, c)
		return s.commitUpload(complete, complete.display)
	}

	if uint64(len(command.Payload)) > s.limits.MaxUploadBytes {
		return s.failure(c, imageID, ErrPayloadTooLarge)
	}
	if c.HasMore && c.More == 1 {
		s.upload = &upload{
			controls: c,
			imageID:  imageID,
			// The session keeps the payload across Process calls, so it must
			// not alias the caller's (possibly borrowed) bytes.
			payload: append([]byte(nil), command.Payload...),
			chunks:  1,
			display: display,
			origin:  s.origin,
		}
		return nil, nil, nil
	}
	return s.commitUpload(upload{controls: c, imageID: imageID, payload: command.Payload, chunks: 1, display: display, origin: s.origin}, display)
}

func (s *Session) commitUpload(value upload, display bool) ([][]byte, *Mutation, error) {
	if uint64(len(value.payload)) > s.limits.MaxPayloadBytes || uint64(len(value.payload)) > s.limits.MaxUploadBytes {
		return s.failure(value.controls, value.imageID, ErrPayloadTooLarge)
	}
	decoded, err := decodeImagePayload(value.payload, value.controls, s.limits)
	if err != nil {
		return s.failure(value.controls, value.imageID, err)
	}
	format := value.controls.Format
	if !value.controls.HasFormat {
		format = FormatRGBA
	}
	width, height, err := imageGeometry(decoded, format, value.controls, s.limits)
	if err != nil {
		return s.failure(value.controls, value.imageID, err)
	}
	if s.scene == nil {
		return s.failure(value.controls, value.imageID, ErrNoScene)
	}
	persistent := value.controls.HasImageID && value.controls.ImageID != 0 || value.controls.HasImageNumber
	old, replacing := s.images[value.imageID]
	if !persistent {
		replacing = false
	}
	if !replacing && s.scene.Usage().Assets >= s.limits.MaxImages {
		if !s.evictForBudget(1, uint64(len(decoded)), uint64(width)*uint64(height), graphics.AssetID{}) {
			return s.failure(value.controls, value.imageID, graphics.ErrTooManyAssets)
		}
	}
	if replacing && display {
		// Validate the prospective placement before replacing the asset. A
		// rejected T command must leave both the old asset and its placements
		// available for subsequent use.
		if err := s.validateReplacementPlacement(value.controls, old, width, height); err != nil {
			return s.failure(value.controls, value.imageID, err)
		}
	}
	var assetID graphics.AssetID
	blob := graphics.AssetBlob{
		Encoded: decoded,
		Format:  assetFormat(format),
		Width:   width,
		Height:  height,
	}
	if replacing {
		// Scene replacement is copy-on-write: a rejected new asset leaves the
		// old asset and every placement that references it untouched.
		assetID, err = s.scene.ReplaceAssetOwned(old, blob)
		if isBudgetError(err) && s.evictForBudget(0, uint64(len(decoded)), uint64(width)*uint64(height), old) {
			assetID, err = s.scene.ReplaceAssetOwned(old, blob)
		}
	} else {
		assetID, err = s.scene.AddAssetOwned(blob)
		if isBudgetError(err) && s.evictForBudget(1, uint64(len(decoded)), uint64(width)*uint64(height), graphics.AssetID{}) {
			assetID, err = s.scene.AddAssetOwned(blob)
		}
	}
	if err != nil {
		return s.failure(value.controls, value.imageID, err)
	}
	// Map the id to its new data first, so that dropping the old data keeps
	// the image and its number.
	if persistent {
		s.images[value.imageID] = assetID
		// Without an id or a number, no later command can place the image.
		if !display {
			s.awaiting = assetID
		}
	}
	if replacing {
		s.removeMappingsForAsset(old)
	}
	if value.controls.HasImageNumber {
		s.imageNumbers[value.controls.ImageNumber] = append(s.imageNumbers[value.controls.ImageNumber], value.imageID)
	}
	childID := s.nextChild
	s.nextChild++
	s.children[childID] = Child{ID: childID, ImageID: value.imageID, AssetID: assetID}
	mutation := &Mutation{Kind: MutationUpload, ImageID: value.imageID, ChildID: childID, AssetID: assetID}
	if display {
		responses, placementMutation, placeErr := s.place(value.controls, value.imageID, assetID, value.origin)
		if placementMutation != nil {
			mutation.Kind = MutationPlacement
			mutation.PlacementID = placementMutation.PlacementID
			mutation.ScenePlacementID = placementMutation.ScenePlacementID
		}
		if placeErr != nil {
			// T (transmit and display) is one protocol operation. Do not
			// leave an uploaded asset behind when its placement is rejected.
			_ = s.scene.RemoveAssetCascade(assetID)
			if persistent {
				delete(s.images, value.imageID)
			}
			// Also without I: an image sent again by id had kept its number.
			s.dropImageNumbers()
			delete(s.children, childID)
			failureResponses, _, failureErr := s.failure(value.controls, value.imageID, placeErr)
			return failureResponses, nil, failureErr
		}
		return s.success(value.controls, value.imageID, responses...), mutation, nil
	}
	return s.success(value.controls, value.imageID), mutation, nil
}

func decodeImagePayload(payload []byte, controls Controls, limits Limits) ([]byte, error) {
	decoded, err := DecodeBase64(payload)
	if err != nil {
		return nil, err
	}
	if !controls.HasCompression {
		return decoded, nil
	}
	if controls.Compression != CompressionZlib {
		return nil, ErrUnsupported
	}
	zr, err := zlib.NewReader(bytes.NewReader(decoded))
	if err != nil {
		return nil, fmt.Errorf("%w: zlib: %v", ErrInvalidCommand, err)
	}
	defer func() { _ = zr.Close() }()
	limit := limits.MaxDecodedBytes
	if limit >= math.MaxInt64 {
		limit = math.MaxInt64 - 1
	}
	decompressed, err := io.ReadAll(io.LimitReader(zr, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("%w: zlib: %v", ErrInvalidCommand, err)
	}
	if uint64(len(decompressed)) > limits.MaxDecodedBytes {
		return nil, ErrPayloadTooLarge
	}
	return decompressed, nil
}

func assetFormat(format Format) graphics.AssetFormat {
	switch format {
	case FormatRGB:
		return graphics.AssetFormatRGB
	case FormatRGBA:
		return graphics.AssetFormatRGBA
	case FormatPNG:
		return graphics.AssetFormatPNG
	default:
		return graphics.AssetFormatUnknown
	}
}

func imageGeometry(data []byte, format Format, c Controls, limits Limits) (int64, int64, error) {
	if format == FormatPNG {
		config, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return 0, 0, fmt.Errorf("%w: %v", ErrInvalidPNG, err)
		}
		if config.Width <= 0 || config.Height <= 0 {
			return 0, 0, ErrInvalidPNG
		}
		if uint64(config.Width) > limits.MaxDimension || uint64(config.Height) > limits.MaxDimension {
			return 0, 0, ErrPayloadTooLarge
		}
		pixels, ok := checkedProduct(uint64(config.Width), uint64(config.Height))
		depth := uint64(4)
		if config.ColorModel == color.NRGBA64Model || config.ColorModel == color.RGBA64Model {
			depth = 8 // the decoder keeps 16 bits per channel
		}
		decodedBytes, bytesOK := checkedProduct(pixels, depth)
		if !ok || !bytesOK || pixels > limits.MaxDecodedPixels || decodedBytes > limits.MaxDecodedBytes {
			return 0, 0, ErrPayloadTooLarge
		}
		// Decode, rather than only DecodeConfig, so malformed/truncated IDAT
		// data and CRC failures are rejected by the standard library.
		if _, err := png.Decode(bytes.NewReader(data)); err != nil {
			return 0, 0, fmt.Errorf("%w: %v", ErrInvalidPNG, err)
		}
		return int64(config.Width), int64(config.Height), nil
	}
	if !format.Valid() {
		return 0, 0, ErrUnsupported
	}
	if !c.HasWidth || !c.HasHeight || c.Width == 0 || c.Height == 0 {
		return 0, 0, fmt.Errorf("%w: raw format needs s and v", ErrInvalidCommand)
	}
	if c.Width > limits.MaxDimension || c.Height > limits.MaxDimension {
		return 0, 0, ErrPayloadTooLarge
	}
	pixels, ok := checkedProduct(c.Width, c.Height)
	if !ok || pixels > limits.MaxDecodedPixels {
		return 0, 0, ErrPayloadTooLarge
	}
	channels := uint64(3)
	if format == FormatRGBA {
		channels = 4
	}
	rowBytes, ok := checkedProduct(c.Height, channels)
	if !ok {
		return 0, 0, ErrPayloadTooLarge
	}
	expected, ok := checkedProduct(c.Width, rowBytes)
	if !ok || expected > limits.MaxDecodedBytes {
		return 0, 0, ErrPayloadTooLarge
	}
	if uint64(len(data)) != expected {
		return 0, 0, fmt.Errorf("%w: raw payload has %d bytes, want %d", ErrInvalidCommand, len(data), expected)
	}
	return int64(c.Width), int64(c.Height), nil
}

func (s *Session) put(c Controls) ([][]byte, *Mutation, error) {
	imageID, assetID, ok := s.resolveImage(c)
	if !ok {
		return s.failure(c, responseImageID(c), ErrImageNotFound)
	}
	responses, mutation, err := s.place(c, imageID, assetID, s.origin)
	if err != nil {
		failureResponses, _, failureErr := s.failure(c, imageID, err)
		return failureResponses, nil, failureErr
	}
	return s.success(c, imageID, responses...), mutation, nil
}

func (s *Session) validateReplacementPlacement(c Controls, old graphics.AssetID, width, height int64) error {
	if unsupportedPlacement(c) {
		return ErrUnsupported
	}
	if _, err := placementSpec(c, old, width, height, s.origin); err != nil {
		return err
	}
	snapshot := s.scene.Snapshot()
	removedScene := uint64(0)
	for _, placement := range snapshot.Placements() {
		if placement.AssetID() == old {
			removedScene++
		}
	}
	removedSession := uint64(0)
	for _, mapped := range s.placements {
		placement, ok := snapshot.Placement(mapped)
		if !ok || placement.AssetID() == old {
			removedSession++
		}
	}
	projectedSession := uint64(len(s.placements)) - removedSession
	projectedScene := snapshot.Usage().Placements - removedScene
	needsSlot := true
	if c.HasPlacementID && c.PlacementID != 0 {
		if mapped, ok := s.placements[placementKey{imageID: c.ImageID, placementID: c.PlacementID}]; ok {
			if placement, ok := snapshot.Placement(mapped); ok && placement.AssetID() != old {
				needsSlot = false
			}
		}
	}
	if needsSlot && projectedSession >= s.limits.MaxPlacements {
		return graphics.ErrTooManyPlacements
	}
	if needsSlot && projectedScene >= s.scene.Limits().MaxPlacements {
		return graphics.ErrTooManyPlacements
	}
	if s.scene.Generation() >= ^uint64(0)-1 {
		return graphics.ErrGenerationOverflow
	}
	return nil
}

// unsupportedPlacement reports relative placement keys.
func unsupportedPlacement(c Controls) bool {
	return c.Parent != 0 || c.CellOffsetX != 0 || c.CellOffsetY != 0
}

func placementSpec(c Controls, assetID graphics.AssetID, width, height int64, origin placementOrigin) (graphics.PlacementSpec, error) {
	source := graphics.PixelRect{Width: width, Height: height}
	var err error
	if source.X, err = checkedCoordinate(c.X, c.HasX); err != nil {
		return graphics.PlacementSpec{}, err
	}
	if source.Y, err = checkedCoordinate(c.Y, c.HasY); err != nil {
		return graphics.PlacementSpec{}, err
	}
	// As in Kitty, w=0 and h=0 mean unset: the rest of the image past x, y.
	// A rectangle passing the image edge is cut there. An origin outside the
	// image leaves nothing to show and is rejected below.
	if source.Width, err = checkedDimension(c.SourceWidth, c.SourceWidth != 0, width); err != nil {
		return graphics.PlacementSpec{}, err
	}
	if source.Height, err = checkedDimension(c.SourceHeight, c.SourceHeight != 0, height); err != nil {
		return graphics.PlacementSpec{}, err
	}
	source.Width = min(source.Width, max(width-source.X, 0))
	source.Height = min(source.Height, max(height-source.Y, 0))
	offsetX, err := checkedCoordinate(c.SourceX, c.HasSourceX)
	if err != nil {
		return graphics.PlacementSpec{}, err
	}
	offsetY, err := checkedCoordinate(c.SourceY, c.HasSourceY)
	if err != nil {
		return graphics.PlacementSpec{}, err
	}
	destination := graphics.PixelRect{X: offsetX, Y: offsetY, Width: source.Width, Height: source.Height}
	if origin.set {
		if origin.x > math.MaxInt64 || origin.y > math.MaxInt64 || destination.X > math.MaxInt64-int64(origin.x) || destination.Y > math.MaxInt64-int64(origin.y) {
			return graphics.PlacementSpec{}, ErrIntegerOverflow
		}
		destination.X += int64(origin.x)
		destination.Y += int64(origin.y)
	}
	if !source.Valid() || !destination.Valid() {
		return graphics.PlacementSpec{}, graphics.ErrInvalidRect
	}
	assetBounds := graphics.PixelRect{Width: width, Height: height}
	clipped, ok := assetBounds.Intersect(source)
	if !ok || clipped != source {
		return graphics.PlacementSpec{}, graphics.ErrInvalidPlacement
	}
	// As in Kitty, c=0 and r=0 mean "unset". When only one is set, the other
	// is derived to keep the aspect ratio of the displayed source rectangle.
	var cells graphics.CellRect
	var explicitCols, explicitRows bool
	hasCells := (c.HasColumns && c.Columns != 0) || (c.HasRows && c.Rows != 0)
	if hasCells {
		if c.Columns > math.MaxInt64 || c.Rows > math.MaxInt64 {
			return graphics.PlacementSpec{}, fmt.Errorf("%w: c/r", ErrInvalidCommand)
		}
		columns, rows := int64(c.Columns), int64(c.Rows)
		if !c.HasColumns {
			columns = 0
		}
		if !c.HasRows {
			rows = 0
		}
		explicitCols, explicitRows = columns != 0, rows != 0
		// Unknown cell size: assume a 1:2 (width:height) cell, which is only
		// used for its ratio.
		cellW, cellH := origin.cellW, origin.cellH
		if cellW <= 0 || cellH <= 0 {
			cellW, cellH = 1, 2
		}
		var ok bool
		if columns == 0 {
			columns, ok = deriveCells(rows, source.Height, source.Width, cellH, cellW)
		} else if rows == 0 {
			rows, ok = deriveCells(columns, source.Width, source.Height, cellW, cellH)
		} else {
			ok = true
		}
		if !ok {
			return graphics.PlacementSpec{}, ErrIntegerOverflow
		}
		cells = graphics.CellRect{X: signedCoordinateInt(c.CellOffsetX, c.HasCellOffsetX), Y: signedCoordinateInt(c.CellOffsetY, c.HasCellOffsetY), Width: columns, Height: rows}
		if !cells.Valid() {
			return graphics.PlacementSpec{}, graphics.ErrInvalidRect
		}
		// With a known cell size, Kitty stretches the image to the cell box
		// only when both c and r are given. With a single axis it scales that
		// axis to the cell span and keeps the source aspect ratio.
		if origin.cellW > 0 && origin.cellH > 0 {
			w, h, ok := scaledDestination(explicitCols, explicitRows, columns, rows, origin.cellW, origin.cellH, offsetX, offsetY, source.Width, source.Height)
			if !ok {
				return graphics.PlacementSpec{}, ErrIntegerOverflow
			}
			destination.Width, destination.Height = w, h
			if !destination.Valid() {
				return graphics.PlacementSpec{}, graphics.ErrInvalidRect
			}
		}
	}
	// A Kitty put fully replaces the placement geometry, so HasCells is always
	// set: a re-put without c/r clears the previous cells and axis flags.
	spec := graphics.PlacementSpec{Asset: assetID, Source: source, Destination: destination, Cells: cells, HasCells: true, ExplicitColumns: explicitCols, ExplicitRows: explicitRows}
	// An omitted z is 0, so a re-put does not inherit the previous layer.
	spec.Layer, spec.HasLayer = c.Layer, true
	return spec, nil
}

// scaledDestination returns the destination pixel size for a cell-sized
// placement. Both axes explicit stretch to the cell box; one explicit axis
// spans its cells and the other follows the source aspect ratio (rounded,
// minimum 1). As in Kitty, the pixel offsets (X=, Y=) are clamped to cell-1
// and shift only the top/left edge: the right/bottom edge stays on the cell
// box, so an explicit span shrinks by its offset and a follow axis derives
// from that reduced span. The boolean is false on overflow.
func scaledDestination(explicitCols, explicitRows bool, columns, rows, cellW, cellH, offsetX, offsetY, srcW, srcH int64) (int64, int64, bool) {
	span := func(n, cell, offset int64) (int64, bool) {
		v, ok := checkedProduct(uint64(n), uint64(cell))
		if !ok || v > math.MaxInt64 {
			return 0, false
		}
		return int64(v) - min(max(offset, 0), cell-1), true
	}
	follow := func(given, givenSrc, otherSrc int64) (int64, bool) {
		num := new(big.Int).Mul(big.NewInt(given), big.NewInt(otherSrc))
		num.Mul(num, big.NewInt(2))
		num.Add(num, big.NewInt(givenSrc))
		q := num.Quo(num, new(big.Int).Lsh(big.NewInt(givenSrc), 1))
		if !q.IsInt64() {
			return 0, false
		}
		return max(q.Int64(), 1), true
	}
	switch {
	case explicitCols && !explicitRows:
		w, ok := span(columns, cellW, offsetX)
		if !ok {
			return 0, 0, false
		}
		h, ok := follow(w, srcW, srcH)
		return w, h, ok
	case explicitRows && !explicitCols:
		h, ok := span(rows, cellH, offsetY)
		if !ok {
			return 0, 0, false
		}
		w, ok := follow(h, srcH, srcW)
		return w, h, ok
	default:
		w, okW := span(columns, cellW, offsetX)
		h, okH := span(rows, cellH, offsetY)
		return w, h, okW && okH
	}
}

// deriveCells returns the cell count along the unspecified axis that preserves
// the source aspect ratio: ceil(given*givenCell*otherSrc / (givenSrc*otherCell)).
// All inputs are positive, so the result is at least 1. The boolean is false
// if an input is not positive or the result does not fit in int64.
func deriveCells(given, givenSrc, otherSrc, givenCell, otherCell int64) (int64, bool) {
	if given <= 0 || givenSrc <= 0 || otherSrc <= 0 || givenCell <= 0 || otherCell <= 0 {
		return 0, false
	}
	num := new(big.Int).Mul(big.NewInt(given), big.NewInt(givenCell))
	num.Mul(num, big.NewInt(otherSrc))
	den := new(big.Int).Mul(big.NewInt(givenSrc), big.NewInt(otherCell))
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	if r.Sign() != 0 {
		q.Add(q, big.NewInt(1))
	}
	if !q.IsInt64() {
		return 0, false
	}
	return q.Int64(), true
}

func (s *Session) place(c Controls, imageID uint64, assetID graphics.AssetID, origin placementOrigin) ([][]byte, *Mutation, error) {
	if unsupportedPlacement(c) {
		return nil, nil, ErrUnsupported
	}
	if s.scene == nil {
		return nil, nil, ErrNoScene
	}
	asset, ok := s.scene.Snapshot().Asset(assetID)
	if !ok {
		return nil, nil, ErrImageNotFound
	}
	spec, err := placementSpec(c, assetID, asset.Width(), asset.Height(), origin)
	if err != nil {
		return nil, nil, err
	}
	placementID := c.PlacementID
	implicit := imageID == 0 || placementID == 0
	if implicit {
		var ok bool
		placementID, ok = s.takePlacementID(imageID)
		if !ok {
			return nil, nil, graphics.ErrIdentifierOverflow
		}
	}
	key := placementKey{imageID: imageID, placementID: placementID, implicit: implicit}
	if existing, ok := s.placements[key]; ok {
		if err := s.scene.UpdatePlacement(existing, spec); err != nil {
			return nil, nil, err
		}
		return nil, &Mutation{Kind: MutationPlacement, ImageID: imageID, AssetID: assetID, PlacementID: placementID, ScenePlacementID: existing}, nil
	}
	if uint64(len(s.placements)) >= s.limits.MaxPlacements {
		return nil, nil, graphics.ErrTooManyPlacements
	}
	sceneID, err := s.scene.Place(spec)
	if err != nil {
		return nil, nil, err
	}
	s.placements[key] = sceneID
	// Deletes leave their entries behind, so it is dropped, to be made again by
	// the next scroll which needs it, once those are most of it.
	if len(s.placementKeys) > 2*len(s.placements)+64 {
		s.placementKeys = nil
	} else if s.placementKeys != nil {
		s.placementKeys[sceneID] = key
	}
	s.placed(assetID)
	return nil, &Mutation{Kind: MutationPlacement, ImageID: imageID, AssetID: assetID, PlacementID: placementID, ScenePlacementID: sceneID}, nil
}

// placed ends the wait of an upload for its placement.
func (s *Session) placed(asset graphics.AssetID) {
	if s.awaiting == asset {
		s.awaiting = graphics.AssetID{}
	}
}

func (s *Session) query(command Command) ([][]byte, *Mutation, error) {
	c := command.Controls
	if len(command.Payload) == 0 {
		return s.failure(c, responseImageID(c), ErrInvalidCommand)
	}
	decoded, err := decodeImagePayload(command.Payload, c, s.limits)
	if err != nil {
		return s.failure(c, responseImageID(c), err)
	}
	format := c.Format
	if !c.HasFormat {
		format = FormatRGBA
	}
	if _, _, err := imageGeometry(decoded, format, c, s.limits); err != nil {
		return s.failure(c, responseImageID(c), err)
	}
	return s.success(c, responseImageID(c)), nil, nil
}

func (s *Session) delete(c Controls) ([][]byte, *Mutation, error) {
	target := c.Delete
	if !c.HasDelete {
		target = DeleteAll
	}
	responseID := responseImageID(c)
	switch target {
	case DeleteImage, DeleteNumber:
		id, asset, selected := s.deleteSelection(c, target == DeleteNumber)
		if !selected || s.scene == nil {
			return s.failure(c, responseID, ErrImageNotFound)
		}
		keys := s.placementKeysForAsset(asset)
		if c.HasPlacementID && c.PlacementID != 0 {
			keys = []placementKey{{imageID: id, placementID: c.PlacementID}}
		}
		if err := s.removePlacements(keys); err != nil {
			return s.failure(c, id, err)
		}
		return s.success(c, id), &Mutation{Kind: MutationDeletePlacements, ImageID: id, AssetID: asset}, nil
	case DeleteImageNumber, DeleteNumberData:
		id, asset, selected := s.deleteSelection(c, target == DeleteNumberData)
		if !selected {
			return s.failure(c, responseID, ErrImageNotFound)
		}
		if s.scene == nil {
			return s.failure(c, id, ErrNoScene)
		}
		if c.HasPlacementID && c.PlacementID != 0 {
			key := placementKey{imageID: id, placementID: c.PlacementID}
			if _, ok := s.placements[key]; !ok {
				return s.success(c, id), nil, nil
			}
			if err := s.removePlacements([]placementKey{key}); err != nil {
				return s.failure(c, id, err)
			}
			// The data stays while another placement still shows it.
			if len(s.placementKeysForAsset(asset)) != 0 {
				return s.success(c, id), &Mutation{Kind: MutationDeletePlacements, ImageID: id, AssetID: asset}, nil
			}
		}
		s.removeMappingsForAsset(asset)
		if err := s.scene.RemoveAssetCascade(asset); err != nil {
			return s.failure(c, id, err)
		}
		return s.success(c, id), &Mutation{Kind: MutationDeleteImage, ImageID: id, AssetID: asset}, nil
	case DeleteAll:
		// d=a: the placements visible on screen. Those in scrollback stay, and
		// so does all image data.
		if s.scene == nil {
			return s.failure(c, responseID, ErrNoScene)
		}
		if err := s.removePlacementsWhere(true); err != nil {
			return s.failure(c, responseID, err)
		}
		return s.success(c, responseID), &Mutation{Kind: MutationDeletePlacements}, nil
	case DeleteCell, DeleteCellAll:
		// Kitty d=p/P deletes by cell intersection, not by placement ID or
		// all placements. Those selectors remain unsupported until the scene
		// tracks terminal cell anchors.
		return s.failure(c, responseID, ErrUnsupported)
	case DeleteAllImages:
		if s.scene == nil {
			return s.failure(c, responseID, ErrNoScene)
		}
		kind, err := s.deleteScreenImages()
		if err != nil {
			return s.failure(c, responseID, err)
		}
		return s.success(c, responseID), &Mutation{Kind: kind}, nil
	default:
		return s.failure(c, responseID, ErrUnsupported)
	}
}

// ScrollPlacements scrolls the scene as Scene.ScrollPlacements does, for a
// terminal scrolling its screen, and forgets what it removed.
func (s *Session) ScrollPlacements(dy, floor int64) error {
	if s == nil || s.scene == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	removed, released, err := s.scene.ScrollPlacements(dy, floor)
	if err != nil || len(removed) == 0 {
		return err
	}
	// Made again once it lists mostly placements removed by other means.
	if s.placementKeys == nil || len(s.placementKeys) > 2*(len(s.placements)+len(removed)) {
		s.placementKeys = make(map[graphics.PlacementID]placementKey, len(s.placements))
		for key, id := range s.placements {
			s.placementKeys[id] = key
		}
	}
	for _, id := range removed {
		if key, ok := s.placementKeys[id]; ok {
			delete(s.placements, key)
		}
		delete(s.placementKeys, id)
	}
	if len(released) != 0 {
		gone := make(map[graphics.AssetID]bool, len(released))
		for _, asset := range released {
			gone[asset] = true
		}
		s.forgetAssets(gone)
	}
	return nil
}

// DeleteScrollbackPlacements removes the placements entirely above the top edge
// of the screen, for a terminal erasing its scrollback. Image data and mappings
// are kept, as is a pending upload; no Kitty delete command selects these.
func (s *Session) DeleteScrollbackPlacements() error {
	if s == nil || s.scene == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.removePlacementsWhere(false)
}

// removePlacementsWhere removes the session's placements which reach the screen,
// or those which do not. It forgets those the scene no longer has.
func (s *Session) removePlacementsWhere(reaching bool) error {
	snapshot := s.scene.Snapshot()
	var keys []placementKey
	for key, mapped := range s.placements {
		placement, ok := snapshot.Placement(mapped)
		switch {
		case !ok:
			delete(s.placements, key)
		case reachesScreen(placement) == reaching:
			keys = append(keys, key)
		}
	}
	return s.removePlacements(keys)
}

// reachesScreen reports whether a placement shows below the top edge of the
// screen. Placement positions are relative to that edge, so one ending at or
// above it is entirely in scrollback. Without a cell pixel size placements stay
// at the origin and always reach the screen.
func reachesScreen(placement graphics.PlacementView) bool {
	bottom, valid := placement.Destination().Bottom()
	return !valid || bottom > 0
}

// deleteScreenImages applies d=A in one scene generation: it removes the
// placements which reach the screen, then the data and mappings of every image
// left without a placement. It returns MutationClear when nothing is left.
func (s *Session) deleteScreenImages() (MutationKind, error) {
	snapshot := s.scene.Snapshot()
	placements, own := s.scenePlacements(snapshot)
	kept := make(map[graphics.AssetID]bool)
	for _, placement := range placements {
		if !reachesScreen(placement) {
			kept[placement.AssetID()] = true
		}
	}
	gone := make(map[graphics.AssetID]bool)
	for _, asset := range snapshot.Assets() {
		if !kept[asset.ID()] {
			gone[asset.ID()] = true
		}
	}
	if err := s.removeFromScene(placements, own, reachesScreen, gone); err != nil {
		return 0, err
	}
	if len(kept) == 0 {
		return MutationClear, nil
	}
	return MutationDeletePlacements, nil
}

// deleteSelection finds the image a delete names: by the I key alone when
// byNumber is set, else by the i key alone.
func (s *Session) deleteSelection(c Controls, byNumber bool) (uint64, graphics.AssetID, bool) {
	if byNumber {
		c.HasImageID = false
	} else {
		c.HasImageNumber = false
	}
	return s.resolveImage(c)
}

func (s *Session) placementKeysForAsset(asset graphics.AssetID) []placementKey {
	if s.scene == nil {
		return nil
	}
	snapshot := s.scene.Snapshot()
	keys := make([]placementKey, 0)
	for key, mapped := range s.placements {
		placement, ok := snapshot.Placement(mapped)
		if ok && placement.AssetID() == asset {
			keys = append(keys, key)
		}
	}
	return keys
}

func (s *Session) removePlacements(ids []placementKey) error {
	if len(ids) == 0 {
		return nil
	}
	operations := make([]graphics.Operation, 0, len(ids))
	for _, id := range ids {
		mapped, ok := s.placements[id]
		if !ok {
			continue
		}
		operations = append(operations, graphics.Operation{
			Kind:        graphics.OperationRemovePlacement,
			PlacementID: mapped,
		})
	}
	if len(operations) == 0 {
		return nil
	}
	if err := s.scene.ApplyOperations(operations); err != nil {
		return err
	}
	for _, id := range ids {
		delete(s.placements, id)
	}
	return nil
}

func (s *Session) removeMappingsForAsset(asset graphics.AssetID) {
	s.forgetAssets(map[graphics.AssetID]bool{asset: true})
	if s.scene != nil {
		snapshot := s.scene.Snapshot()
		for placementID, mapped := range s.placements {
			placement, ok := snapshot.Placement(mapped)
			if !ok || placement.AssetID() == asset {
				delete(s.placements, placementID)
			}
		}
	}
}

// forgetAssets drops what names the assets in gone, their placements aside.
func (s *Session) forgetAssets(gone map[graphics.AssetID]bool) {
	maps.DeleteFunc(s.images, func(_ uint64, asset graphics.AssetID) bool { return gone[asset] })
	s.dropImageNumbers()
	maps.DeleteFunc(s.children, func(_ uint64, child Child) bool { return gone[child.AssetID] })
}

// dropImageNumbers forgets the numbers of images which are no longer mapped.
func (s *Session) dropImageNumbers() {
	for number, ids := range s.imageNumbers {
		ids = slices.DeleteFunc(ids, func(id uint64) bool {
			_, ok := s.images[id]
			return !ok
		})
		if len(ids) == 0 {
			delete(s.imageNumbers, number)
			continue
		}
		s.imageNumbers[number] = ids
	}
}

func continuationControlsAllowed(current, initial Controls) bool {
	if current.HasAction {
		initialAction := initial.Action
		if !initial.HasAction {
			initialAction = ActionTransmit
		}
		if current.Action != initialAction {
			return false
		}
	}
	return !current.HasCompression && !current.HasFormat && !current.HasImageID &&
		!current.HasImageNumber && !current.HasWidth && !current.HasHeight &&
		!current.HasColumns && !current.HasRows && !current.HasX && !current.HasY &&
		!current.HasSourceWidth && !current.HasSourceHeight && !current.HasLayer &&
		!current.HasPlacementID && !current.HasDelete && !current.HasTransmission &&
		!current.HasCursor && !current.HasSourceX && !current.HasSourceY &&
		!current.HasCellOffsetX && !current.HasCellOffsetY && !current.HasParent
}

func (s *Session) resolveImage(c Controls) (uint64, graphics.AssetID, bool) {
	if c.HasImageID {
		asset, ok := s.images[c.ImageID]
		return c.ImageID, asset, ok
	}
	if c.HasImageNumber {
		ids := s.imageNumbers[c.ImageNumber]
		if len(ids) == 0 {
			return 0, graphics.AssetID{}, false
		}
		imageID := ids[len(ids)-1]
		asset, ok := s.images[imageID]
		return imageID, asset, ok
	}
	return 0, graphics.AssetID{}, false
}

func responseImageID(c Controls) uint64 {
	if c.HasImageID {
		return c.ImageID
	}
	return 0
}

func controlsImageID(c Controls) uint64 { return responseImageID(c) }

func (s *Session) nextImageID() uint64 {
	for id := uint64(1); ; id++ {
		if _, ok := s.images[id]; !ok {
			return id
		}
	}
}

func (s *Session) takePlacementID(imageID uint64) (uint64, bool) {
	for s.nextPlacement != 0 && s.nextPlacement <= MaxKittyID {
		id := s.nextPlacement
		if s.nextPlacement == MaxKittyID {
			s.nextPlacement = 0
		} else {
			s.nextPlacement++
		}
		_, named := s.placements[placementKey{imageID: imageID, placementID: id}]
		_, unnamed := s.placements[placementKey{imageID: imageID, placementID: id, implicit: true}]
		if !named && !unnamed {
			return id, true
		}
	}
	return 0, false
}

func checkedProduct(left, right uint64) (uint64, bool) {
	if left != 0 && right > math.MaxUint64/left {
		return 0, false
	}
	return left * right, true
}

func checkedCoordinate(n uint64, present bool) (int64, error) {
	if !present {
		return 0, nil
	}
	if n > math.MaxInt64 {
		return 0, ErrIntegerOverflow
	}
	return int64(n), nil
}

func checkedDimension(n uint64, present bool, fallback int64) (int64, error) {
	if !present {
		return fallback, nil
	}
	if n > math.MaxInt64 {
		return 0, ErrIntegerOverflow
	}
	return int64(n), nil
}

func signedCoordinateInt(n int64, present bool) int64 {
	if !present {
		return 0
	}
	return n
}

func (s *Session) success(c Controls, imageID uint64, prior ...[]byte) [][]byte {
	responses := prior
	if responseRequested(c) && c.Quiet != QuietSuccess && c.Quiet != QuietAll && !neverAnswered(c) {
		response := makeControlResponse(c, imageID, "OK")
		if uint64(len(response)) <= s.limits.MaxResponseBytes {
			responses = append(responses, response)
		}
	}
	return responses
}

// neverAnswered reports a delete, which Kitty answers neither way.
func neverAnswered(c Controls) bool {
	return c.HasAction && c.Action == ActionDelete
}

// responseRequested matches Kitty's response routing: commands without a
// non-zero image ID or image number are anonymous and never receive replies.
func responseRequested(c Controls) bool {
	return c.HasImageID && c.ImageID != 0 || c.HasImageNumber && c.ImageNumber != 0
}

func makeControlResponse(c Controls, imageID uint64, code string) []byte {
	if !c.HasImageNumber && c.PlacementID == 0 {
		return MakeResponse(imageID, code)
	}
	if code == "" {
		code = "OK"
	}
	keys := "i=" + strconv.FormatUint(imageID, 10)
	if c.HasImageNumber {
		keys += ",I=" + strconv.FormatUint(c.ImageNumber, 10)
	}
	if c.PlacementID != 0 {
		keys += ",p=" + strconv.FormatUint(c.PlacementID, 10)
	}
	return []byte(responsePrefix + keys + ";" + code + responseSuffix)
}

func (s *Session) failure(c Controls, imageID uint64, err error) ([][]byte, *Mutation, error) {
	if err == nil {
		err = ErrInvalidCommand
	}
	if responseRequested(c) && c.Quiet != QuietAll && !neverAnswered(c) {
		code := errorCode(err)
		response := makeControlResponse(c, imageID, code)
		if uint64(len(response)) <= s.limits.MaxResponseBytes {
			return [][]byte{response}, nil, err
		}
	}
	return nil, nil, err
}

func (s *Session) abortUpload(c Controls, imageID uint64, err error) ([][]byte, *Mutation, error) {
	s.upload = nil
	return s.failure(c, imageID, err)
}

func errorCode(err error) string {
	switch {
	case err == nil:
		return "OK"
	case errorsIs(err, ErrImageNotFound), errorsIs(err, ErrPlacementNotFound), errorsIs(err, graphics.ErrAssetNotFound), errorsIs(err, graphics.ErrPlacementNotFound):
		return "ENOENT"
	case errorsIs(err, ErrPayloadTooLarge), errorsIs(err, ErrAPCTooLarge), errorsIs(err, graphics.ErrEncodedBudget), errorsIs(err, graphics.ErrDecodedPixelBudget):
		return "E2BIG"
	case errorsIs(err, ErrUnsupported), errorsIs(err, ErrUnknownAction):
		return "ENOTSUP"
	default:
		return "EINVAL"
	}
}

// errorsIs is kept local to make error-code selection explicit and avoid
// leaking any protocol error implementation details in the public API.
func errorsIs(err, target error) bool {
	for err != nil {
		if err == target {
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func mergeControls(base, override Controls) Controls {
	out := base
	if override.HasAction {
		out.Action, out.HasAction = override.Action, true
	}
	if override.HasCompression {
		out.Compression, out.HasCompression = override.Compression, true
	}
	if override.HasFormat {
		out.Format, out.HasFormat = override.Format, true
	}
	if override.HasImageID {
		out.ImageID, out.HasImageID = override.ImageID, true
	}
	if override.HasImageNumber {
		out.ImageNumber, out.HasImageNumber = override.ImageNumber, true
	}
	if override.HasMore {
		out.More, out.HasMore = override.More, true
	}
	if override.HasQuiet {
		out.Quiet, out.HasQuiet = override.Quiet, true
	}
	if override.HasWidth {
		out.Width, out.HasWidth = override.Width, true
	}
	if override.HasHeight {
		out.Height, out.HasHeight = override.Height, true
	}
	if override.HasColumns {
		out.Columns, out.HasColumns = override.Columns, true
	}
	if override.HasRows {
		out.Rows, out.HasRows = override.Rows, true
	}
	if override.HasX {
		out.X, out.HasX = override.X, true
	}
	if override.HasY {
		out.Y, out.HasY = override.Y, true
	}
	if override.HasSourceWidth {
		out.SourceWidth, out.HasSourceWidth = override.SourceWidth, true
	}
	if override.HasSourceHeight {
		out.SourceHeight, out.HasSourceHeight = override.SourceHeight, true
	}
	if override.HasLayer {
		out.Layer, out.HasLayer = override.Layer, true
	}
	if override.HasPlacementID {
		out.PlacementID, out.HasPlacementID = override.PlacementID, true
	}
	if override.HasDelete {
		out.Delete, out.HasDelete = override.Delete, true
	}
	if override.HasTransmission {
		out.Transmission, out.HasTransmission = override.Transmission, true
	}
	if override.HasCursor {
		out.Cursor, out.HasCursor = override.Cursor, true
	}
	if override.HasSourceX {
		out.SourceX, out.HasSourceX = override.SourceX, true
	}
	if override.HasSourceY {
		out.SourceY, out.HasSourceY = override.SourceY, true
	}
	if override.HasCellOffsetX {
		out.CellOffsetX, out.HasCellOffsetX = override.CellOffsetX, true
	}
	if override.HasCellOffsetY {
		out.CellOffsetY, out.HasCellOffsetY = override.CellOffsetY, true
	}
	if override.HasParent {
		out.Parent, out.HasParent = override.Parent, true
	}
	return out
}
