package extract

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"compressor/internal/safety"
	"compressor/internal/stats"
	"compressor/pkg/types"
	"github.com/klauspost/compress/zstd"
)

func init() {
	zip.RegisterDecompressor(types.ZipMethodZstd, func(r io.Reader) io.ReadCloser {
		zr, err := zstd.NewReader(r)
		if err != nil {
			return nil
		}
		return zr.IOReadCloser()
	})
}

// Engine performs decompression and archive inspection operations.
type Engine struct {
	BombLimits safety.BombLimits
}

// New creates a new extraction engine with default decompression-bomb limits.
func New() *Engine {
	return &Engine{
		BombLimits: safety.DefaultBombLimits(),
	}
}

func (e *Engine) limits() safety.BombLimits {
	if e.BombLimits.MaxEntries == 0 && e.BombLimits.MaxExtractBytes == 0 && e.BombLimits.MaxRatio == 0 {
		return safety.DefaultBombLimits()
	}
	return e.BombLimits
}

// Unpack extracts a zip archive to the target destination directory according to options.
func (e *Engine) Unpack(opts types.UnpackOptions) (*types.ArchiveSummary, error) {
	if opts.ArchivePath == "" {
		return nil, errors.New("archive path must not be empty")
	}
	if opts.DestinationDir == "" {
		return nil, errors.New("destination directory must not be empty")
	}

	fi, statErr := os.Stat(opts.ArchivePath)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return nil, fmt.Errorf("archive %q does not exist", opts.ArchivePath)
		}
		return nil, fmt.Errorf("cannot access %q: %w", opts.ArchivePath, statErr)
	}
	if fi.IsDir() {
		return nil, fmt.Errorf("'%s' is an unpacked folder, not a compressed zip archive to extract", filepath.Base(opts.ArchivePath))
	}

	reader, err := zip.OpenReader(opts.ArchivePath)
	if err != nil {
		return nil, fmt.Errorf("'%s' is not a valid zip archive or is already unpacked", filepath.Base(opts.ArchivePath))
	}
	defer reader.Close()

	startTime := time.Now()
	summary := &types.ArchiveSummary{
		ArchivePath: opts.ArchivePath,
	}
	limits := e.limits()
	var totalDeclaredUncompressed uint64
	var totalCompressed uint64
	var entryCount int
	var actualExtractedBytes int64

	if !opts.DryRun {
		if err := os.MkdirAll(opts.DestinationDir, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create target root directory %q: %w", opts.DestinationDir, err)
		}
	}

	for _, file := range reader.File {
		// Clean and normalize name
		cleanName := filepath.Clean(file.Name)

		// Exclude check
		if safety.MatchExclude(cleanName, opts.ExcludePatterns) {
			continue
		}

		entryCount++
		totalDeclaredUncompressed += file.UncompressedSize64
		totalCompressed += file.CompressedSize64
		if err := safety.ValidateExtractLimits(entryCount, totalDeclaredUncompressed, totalCompressed, limits); err != nil {
			return nil, err
		}

		// Security: Validate path against Zip-Slip traversal attacks
		targetFilePath, err := safety.ValidateDestinationPath(opts.DestinationDir, file.Name)
		if err != nil {
			return nil, fmt.Errorf("security validation failed on entry %q: %w", file.Name, err)
		}

		if file.FileInfo().IsDir() {
			summary.TotalDirs++
			if !opts.DryRun {
				if err := os.MkdirAll(targetFilePath, 0o755); err != nil {
					return nil, fmt.Errorf("failed to create directory %q: %w", targetFilePath, err)
				}
			}
			continue
		}

		summary.TotalFiles++
		summary.UncompressedBytes += int64(file.UncompressedSize64)
		summary.CompressedBytes += int64(file.CompressedSize64)

		if opts.DryRun {
			continue
		}

		// Ensure parent directory exists
		parentDir := filepath.Dir(targetFilePath)
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create parent directory for %q: %w", targetFilePath, err)
		}

		// Check if file exists when overwrite is false
		if !opts.Overwrite && safety.FileExists(targetFilePath) {
			return nil, fmt.Errorf("target file %q already exists (use --force to overwrite)", targetFilePath)
		}

		// Extract file content safely with stream byte cap against spoofed headers
		remainingBytes := limits.MaxExtractBytes - actualExtractedBytes
		written, err := e.extractFile(file, targetFilePath, remainingBytes)
		if err != nil {
			return nil, fmt.Errorf("failed to extract file %q: %w", file.Name, err)
		}
		actualExtractedBytes += written

		if opts.ProgressCallback != nil {
			opts.ProgressCallback(file.Name, summary.UncompressedBytes, summary.TotalFiles)
		}
	}

	summary.Duration = time.Since(startTime)
	summary.CompressionRatio = stats.CalculateRatio(summary.UncompressedBytes, summary.CompressedBytes)
	summary.SpaceSavedBytes, summary.SpaceSavedPercent = stats.CalculateSpaceSaved(summary.UncompressedBytes, summary.CompressedBytes)

	return summary, nil
}

func (e *Engine) extractFile(zf *zip.File, destPath string, remainingLimit int64) (int64, error) {
	rc, err := zf.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()

	// Handle symlinks
	if zf.Mode()&os.ModeSymlink != 0 {
		linkTarget, err := io.ReadAll(io.LimitReader(rc, 4096))
		if err != nil {
			return 0, err
		}
		targetStr := strings.TrimSpace(string(linkTarget))
		// Validate symlink destination
		destDir := filepath.Dir(destPath)
		if err := safety.ValidateSymlinkTarget(destDir, destPath, targetStr); err != nil {
			return 0, err
		}
		_ = os.Remove(destPath)
		return 0, os.Symlink(targetStr, destPath)
	}

	// Create output file with safe permissions
	mode := zf.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}

	out, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return 0, err
	}
	defer out.Close()

	var reader io.Reader = rc
	if remainingLimit > 0 {
		reader = io.LimitReader(rc, remainingLimit+1)
	}

	written, err := io.Copy(out, reader)
	if err != nil {
		return written, err
	}
	if remainingLimit > 0 && written > remainingLimit {
		_ = out.Close()
		_ = os.Remove(destPath)
		return written, fmt.Errorf("%w: extracted stream exceeded remaining size budget of %d bytes", safety.ErrDecompressionBomb, remainingLimit)
	}

	// Restore modification timestamp
	_ = os.Chtimes(destPath, time.Now(), zf.Modified)

	return written, nil
}

// InspectArchive reads an archive's header entries and calculates statistics without extracting.
func (e *Engine) InspectArchive(archivePath string) (*types.ArchiveSummary, error) {
	fi, statErr := os.Stat(archivePath)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return nil, fmt.Errorf("archive %q does not exist", archivePath)
		}
		return nil, fmt.Errorf("cannot access %q: %w", archivePath, statErr)
	}
	if fi.IsDir() {
		return nil, fmt.Errorf("'%s' is an unpacked folder and does not contain packed files to inspect (use 'bo pack' to compress it into a .zip archive)", filepath.Base(archivePath))
	}

	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, fmt.Errorf("'%s' is not a valid zip archive or is already unpacked", filepath.Base(archivePath))
	}
	defer reader.Close()

	summary := &types.ArchiveSummary{
		ArchivePath: archivePath,
		Comment:     reader.Comment,
		Entries:     make([]types.FileEntry, 0, len(reader.File)),
	}

	for _, f := range reader.File {
		entry := types.FileEntry{
			Name:           filepath.Base(f.Name),
			Path:           f.Name,
			OriginalSize:   int64(f.UncompressedSize64),
			CompressedSize: int64(f.CompressedSize64),
			IsDir:          f.FileInfo().IsDir(),
			Mode:           uint32(f.Mode()),
			ModTime:        f.Modified,
			CRC32:          f.CRC32,
			Method:         f.Method,
			Comment:        f.Comment,
		}

		if !entry.IsDir && entry.OriginalSize > 0 {
			entry.CompressionRatio = float64(entry.CompressedSize) / float64(entry.OriginalSize)
		}

		if entry.IsDir {
			summary.TotalDirs++
		} else {
			summary.TotalFiles++
			summary.UncompressedBytes += entry.OriginalSize
			summary.CompressedBytes += entry.CompressedSize
			if summary.CompressionMethod == "" {
				summary.CompressionMethod = types.MethodNameFromID(f.Method)
			}
		}

		summary.Entries = append(summary.Entries, entry)
	}

	if summary.CompressionMethod == "" {
		summary.CompressionMethod = "Store"
	}

	if summary.TotalFiles > 0 {
		summary.AverageFileSize = summary.UncompressedBytes / int64(summary.TotalFiles)
	}
	summary.CompressionRatio = stats.CalculateRatio(summary.UncompressedBytes, summary.CompressedBytes)
	summary.SpaceSavedBytes, summary.SpaceSavedPercent = stats.CalculateSpaceSaved(summary.UncompressedBytes, summary.CompressedBytes)

	return summary, nil
}

// VerifyResult contains integrity and checksum verification details for an archive.
type VerifyResult struct {
	ArchivePath       string        `json:"archive_path"`
	Valid             bool          `json:"valid"`
	SHA256            string        `json:"sha256"`
	ArchiveSizeBytes  int64         `json:"archive_size_bytes"`
	TotalFiles        int           `json:"total_files"`
	TotalDirs         int           `json:"total_dirs"`
	UncompressedBytes int64         `json:"uncompressed_bytes"`
	Duration          time.Duration `json:"duration_ns"`
}

// VerifyArchive checks every entry's path safety, decompression-bomb limits, and CRC32 checksum
// without writing any files to disk, and computes the archive's SHA256 digest.
func (e *Engine) VerifyArchive(archivePath string) (*VerifyResult, error) {
	fi, statErr := os.Stat(archivePath)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return nil, fmt.Errorf("archive %q does not exist", archivePath)
		}
		return nil, fmt.Errorf("cannot access %q: %w", archivePath, statErr)
	}
	if fi.IsDir() {
		return nil, fmt.Errorf("'%s' is a directory, not a zip archive", filepath.Base(archivePath))
	}

	startTime := time.Now()

	f, err := os.Open(archivePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open %q: %w", archivePath, err)
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		f.Close()
		return nil, fmt.Errorf("failed to hash %q: %w", archivePath, err)
	}
	f.Close()
	shaHex := hex.EncodeToString(hasher.Sum(nil))

	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, fmt.Errorf("'%s' is not a valid zip archive: %w", filepath.Base(archivePath), err)
	}
	defer reader.Close()

	limits := e.limits()
	var totalUncompressed uint64
	var totalCompressed uint64
	var entryCount int

	result := &VerifyResult{
		ArchivePath:      archivePath,
		SHA256:           shaHex,
		ArchiveSizeBytes: fi.Size(),
	}

	dummyRoot := filepath.Join(os.TempDir(), "boa-verify-root")

	for _, entry := range reader.File {
		entryCount++
		totalUncompressed += entry.UncompressedSize64
		totalCompressed += entry.CompressedSize64

		if err := safety.ValidateExtractLimits(entryCount, totalUncompressed, totalCompressed, limits); err != nil {
			return nil, err
		}
		if _, err := safety.ValidateDestinationPath(dummyRoot, entry.Name); err != nil {
			return nil, fmt.Errorf("security validation failed on entry %q: %w", entry.Name, err)
		}

		if entry.FileInfo().IsDir() {
			result.TotalDirs++
			continue
		}

		rc, err := entry.Open()
		if err != nil {
			return nil, fmt.Errorf("failed to open entry %q: %w", entry.Name, err)
		}

		crc := crc32.NewIEEE()
		n, copyErr := io.Copy(crc, io.LimitReader(rc, limits.MaxExtractBytes+1))
		closeErr := rc.Close()

		if copyErr != nil {
			return nil, fmt.Errorf("checksum or stream error in %q: %w", entry.Name, copyErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("failed closing entry %q: %w", entry.Name, closeErr)
		}
		if n > limits.MaxExtractBytes {
			return nil, fmt.Errorf("%w: entry %q exceeds size limit", safety.ErrDecompressionBomb, entry.Name)
		}
		if crc.Sum32() != entry.CRC32 {
			return nil, fmt.Errorf("CRC32 mismatch on %q: expected 0x%08x, got 0x%08x", entry.Name, entry.CRC32, crc.Sum32())
		}

		result.TotalFiles++
		result.UncompressedBytes += n
	}

	result.Valid = true
	result.Duration = time.Since(startTime)
	return result, nil
}
