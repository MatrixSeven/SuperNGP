package releasepatch

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"github.com/totallygamerjet/bsdiff"
)

// Limit the dictionary and output so a release build cannot monopolize memory.
const MaxBinary = 16 << 20

func SHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func ReadBinary(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxBinary {
		return nil, errors.New("binary unsuitable for delta upgrade")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxBinary+1))
	if err == nil && (len(data) == 0 || len(data) > MaxBinary) {
		err = errors.New("binary unsuitable for delta upgrade")
	}
	return data, err
}

func Encode(base, target []byte) ([]byte, error) {
	return bsdiff.Diff(base, target)
}

func Decode(base, patch []byte, size int64) ([]byte, error) {
	if size <= 0 || size > MaxBinary || len(patch) < 32 || string(patch[:8]) != "BSDIFF40" ||
		binary.LittleEndian.Uint64(patch[24:32]) != uint64(size) {
		return nil, errors.New("invalid delta output size")
	}
	return bsdiff.Patch(base, patch)
}
