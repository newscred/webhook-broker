package prune

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sync"

	"gocloud.dev/blob"
	_ "gocloud.dev/blob/fileblob"
	_ "gocloud.dev/blob/gcsblob"
	_ "gocloud.dev/blob/s3blob"
)

// Bucket defines the interface for cloud storage operations.
type Bucket interface {
	NewReader(ctx context.Context, key string, opts *blob.ReaderOptions) (Reader, error)
	NewWriter(ctx context.Context, key string, opts *blob.WriterOptions) (Writer, error)
	Copy(ctx context.Context, dstKey, srcKey string, opts *blob.CopyOptions) error
	Exists(ctx context.Context, key string) (bool, error)
}

// Reader defines the interface for reading from cloud storage objects.
type Reader interface {
	io.ReadCloser
	Size() int64
}

// Writer defines the interface for writing to cloud storage objects.
type Writer interface {
	io.WriteCloser
}

// blobBucket implements the Bucket interface using "gocloud.dev/blob".
type blobBucket struct {
	*blob.Bucket
}

// NewReader creates a new Reader for the given object key.
func (b *blobBucket) NewReader(ctx context.Context, key string, opts *blob.ReaderOptions) (Reader, error) {
	return b.Bucket.NewReader(ctx, key, opts)
}

// NewWriter creates a new Writer for the given object key.
func (b *blobBucket) NewWriter(ctx context.Context, key string, opts *blob.WriterOptions) (Writer, error) {
	return b.Bucket.NewWriter(ctx, key, opts)
}

// NewBlobBucket creates a new Bucket using "gocloud.dev/blob".
func NewBlobBucket(bucket *blob.Bucket) Bucket {
	return &blobBucket{bucket}
}

// ArchiveWriteManager writes archive lines into a sequence of segment objects named
// `<base>_<NNNNN><ext>`. Blob writers only publish an object when they are closed, so a segment is durable
// only after Commit returns nil. Callers must not delete the archived source rows before that point;
// anything written to an uncommitted segment is lost if the process dies.
type ArchiveWriteManager struct {
	bucket      Bucket
	objectName  string
	maxSize     int64
	currentSize int64
	segment     int
	mu          sync.Mutex
	writer      Writer
}

// NewArchiveWriteManager creates a manager writing segments derived from objectName. A segment is
// reported as full (see ShouldCommit) once it reaches maxSize bytes.
func NewArchiveWriteManager(bucket Bucket, objectName string, maxSize int64) (*ArchiveWriteManager, error) {
	if bucket == nil {
		return nil, errors.New("archive bucket is required")
	}
	return &ArchiveWriteManager{
		bucket:     bucket,
		objectName: objectName,
		maxSize:    maxSize,
	}, nil
}

func (rm *ArchiveWriteManager) segmentObjectName(segment int) string {
	fileExt := filepath.Ext(rm.objectName)
	baseName := rm.objectName[0 : len(rm.objectName)-len(fileExt)]
	return fmt.Sprintf("%s_%05d%s", baseName, segment, fileExt)
}

// Write appends jsonStr to the current segment, opening a new segment if none is open. The segment writer
// is detached from ctx cancellation so that a cancelled run can still commit what it has written.
func (rm *ArchiveWriteManager) Write(ctx context.Context, jsonStr string) (int, error) {
	rm.mu.Lock()
	defer rm.mu.Unlock()

	if rm.writer == nil {
		writer, err := rm.bucket.NewWriter(context.WithoutCancel(ctx), rm.segmentObjectName(rm.segment), nil)
		if err != nil {
			return 0, fmt.Errorf("failed to create writer: %w", err)
		}
		rm.writer = writer
		rm.currentSize = 0
	}

	n, err := rm.writer.Write([]byte(jsonStr))
	rm.currentSize += int64(n)
	if err != nil {
		return n, fmt.Errorf("failed to write to object: %w", err)
	}
	return n, nil
}

// ShouldCommit reports whether the open segment has reached the configured maximum size.
func (rm *ArchiveWriteManager) ShouldCommit() bool {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return rm.writer != nil && rm.currentSize >= rm.maxSize
}

// Commit closes the open segment, making it durable, and arranges for the next Write to start a new
// segment. It is a no-op when no segment is open. On error the segment must be treated as not archived.
func (rm *ArchiveWriteManager) Commit() error {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.writer == nil {
		return nil
	}
	name := rm.segmentObjectName(rm.segment)
	err := rm.writer.Close()
	rm.writer = nil
	rm.currentSize = 0
	rm.segment++
	if err != nil {
		return fmt.Errorf("failed to commit archive segment %s: %w", name, err)
	}
	return nil
}

// Close commits any open segment.
func (rm *ArchiveWriteManager) Close() error {
	return rm.Commit()
}
