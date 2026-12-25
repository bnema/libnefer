package kv

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"sort"
)

var (
	// ErrCorrupt reports a file that Open cannot decode. The file is left as it
	// is.
	ErrCorrupt = errors.New("kv: corrupt store file")
	// ErrVersion reports an intact store file of a format version that this
	// package does not read. Such an error also matches ErrCorrupt.
	ErrVersion = errors.New("kv: unsupported store version")
	// ErrTooLarge reports a key, a value or a number of entries above the
	// uint32 limit of the file format. Sync and Close then write nothing.
	ErrTooLarge = errors.New("kv: too large for the file format")
)

var fileMagic = [4]byte{'V', 'E', 'V', 'K'}

const (
	fileVersion    uint16 = 3
	filePrefixLen         = 4 + 2 + 4
	entryPrefixLen        = 4 + 4
	crcLen                = 4
)

// checkSize reports whether a length or a count fits its field in the file.
func checkSize(n uint64) error {
	if n > math.MaxUint32 {
		return ErrTooLarge
	}
	return nil
}

func checkSizes(data map[string][]byte) error {
	if err := checkSize(uint64(len(data))); err != nil {
		return err
	}
	for key, value := range data {
		if err := errors.Join(checkSize(uint64(len(key))), checkSize(uint64(len(value)))); err != nil {
			return err
		}
	}
	return nil
}

// encodeFile writes magic | version | count | (keyLen key valLen val)* | crc32.
func encodeFile(data map[string][]byte) []byte {
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	size := filePrefixLen + crcLen
	for _, key := range keys {
		size += entryPrefixLen + len(key) + len(data[key])
	}
	buf := make([]byte, 0, size)
	buf = append(buf, fileMagic[:]...)
	buf = binary.BigEndian.AppendUint16(buf, fileVersion)
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(keys)))
	for _, key := range keys {
		value := data[key]
		buf = binary.BigEndian.AppendUint32(buf, uint32(len(key)))
		buf = append(buf, key...)
		buf = binary.BigEndian.AppendUint32(buf, uint32(len(value)))
		buf = append(buf, value...)
	}
	return appendCRC(buf)
}

func appendCRC(payload []byte) []byte {
	return binary.BigEndian.AppendUint32(payload, crc32.ChecksumIEEE(payload))
}

// decodeFile validates the single trailing CRC and rejects every malformed
// existing file. Callers must not replace or truncate a file that fails here.
func decodeFile(raw []byte) (map[string][]byte, error) {
	// Magic, version and checksum: another version may have a shorter header.
	if len(raw) < len(fileMagic)+2+crcLen {
		return nil, ErrCorrupt
	}
	payload := raw[:len(raw)-crcLen]
	wantCRC := binary.BigEndian.Uint32(raw[len(raw)-crcLen:])
	if crc32.ChecksumIEEE(payload) != wantCRC {
		return nil, ErrCorrupt
	}
	if string(payload[:4]) != string(fileMagic[:]) {
		return nil, ErrCorrupt
	}
	if version := binary.BigEndian.Uint16(payload[4:6]); version != fileVersion {
		return nil, fmt.Errorf("%w %d (%w)", ErrVersion, version, ErrCorrupt)
	}
	if len(payload) < filePrefixLen {
		return nil, ErrCorrupt
	}

	count := binary.BigEndian.Uint32(payload[6:10])
	off := filePrefixLen
	data := make(map[string][]byte)
	for range count {
		keyLen, next, ok := decodeLength(payload, off)
		if !ok {
			return nil, ErrCorrupt
		}
		off = next
		if keyLen > uint64(len(payload)-off) {
			return nil, ErrCorrupt
		}
		key := string(payload[off : off+int(keyLen)])
		off += int(keyLen)
		valueLen, next, ok := decodeLength(payload, off)
		if !ok {
			return nil, ErrCorrupt
		}
		off = next
		if valueLen > uint64(len(payload)-off) {
			return nil, ErrCorrupt
		}
		if _, duplicate := data[key]; duplicate {
			return nil, ErrCorrupt
		}
		data[key] = append([]byte(nil), payload[off:off+int(valueLen)]...)
		off += int(valueLen)
	}
	if off != len(payload) {
		return nil, ErrCorrupt
	}
	return data, nil
}

func decodeLength(payload []byte, off int) (uint64, int, bool) {
	if off < 0 || len(payload)-off < 4 {
		return 0, off, false
	}
	length := uint64(binary.BigEndian.Uint32(payload[off : off+4]))
	if length > uint64(math.MaxInt) {
		return 0, off, false
	}
	return length, off + 4, true
}
