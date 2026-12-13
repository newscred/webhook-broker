package prune

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"gocloud.dev/blob"
	"gocloud.dev/blob/fileblob"
	"gocloud.dev/blob/memblob"
)

// errorWriter is a Writer implementation that fails on Write and/or Close.
type errorWriter struct {
	failWrite bool
	failClose bool
}

func (e *errorWriter) Write(p []byte) (n int, err error) {
	if e.failWrite {
		return 0, errors.New("error on write")
	}
	return len(p), nil
}

func (e *errorWriter) Close() error {
	if e.failClose {
		return errors.New("error on close")
	}
	return nil
}

type errorBucket struct {
	Bucket
	errOnNewWriter bool
	errOnWrite     bool
	errOnClose     bool
}

func (e errorBucket) NewWriter(ctx context.Context, key string, opts *blob.WriterOptions) (Writer, error) {
	if e.errOnNewWriter {
		return nil, errors.New("error on new writer")
	}
	if e.errOnWrite || e.errOnClose {
		return &errorWriter{failWrite: e.errOnWrite, failClose: e.errOnClose}, nil
	}
	return e.Bucket.NewWriter(ctx, key, opts)
}

func readObject(t *testing.T, bucket *blob.Bucket, key string) string {
	t.Helper()
	content, err := bucket.ReadAll(context.Background(), key)
	assert.Nil(t, err)
	return string(content)
}

func listKeys(t *testing.T, bucket *blob.Bucket) []string {
	t.Helper()
	keys := make([]string, 0)
	iter := bucket.List(nil)
	for {
		obj, err := iter.Next(context.Background())
		if err == io.EOF {
			return keys
		}
		assert.Nil(t, err)
		keys = append(keys, obj.Key)
	}
}

func TestArchiveWriteManager(t *testing.T) {
	t.Parallel()

	objectName := "test_archive.jsonl"
	maxSize := int64(1024)

	t.Run("SegmentIsOnlyPublishedOnCommit", func(t *testing.T) {
		t.Parallel()
		memBucket := memblob.OpenBucket(nil)
		rm, err := NewArchiveWriteManager(NewBlobBucket(memBucket), objectName, maxSize)
		assert.Nil(t, err)

		_, err = rm.Write(context.Background(), "line-1\n")
		assert.Nil(t, err)
		exists, err := memBucket.Exists(context.Background(), "test_archive_00000.jsonl")
		assert.Nil(t, err)
		assert.False(t, exists, "segment must not be visible before commit")

		assert.Nil(t, rm.Commit())
		assert.Equal(t, "line-1\n", readObject(t, memBucket, "test_archive_00000.jsonl"))
	})

	t.Run("RotatesIntoNumberedSegments", func(t *testing.T) {
		t.Parallel()
		memBucket := memblob.OpenBucket(nil)
		rm, err := NewArchiveWriteManager(NewBlobBucket(memBucket), objectName, maxSize)
		assert.Nil(t, err)

		first := strings.Repeat("a", int(maxSize)) + "\n"
		_, err = rm.Write(context.Background(), first)
		assert.Nil(t, err)
		assert.True(t, rm.ShouldCommit())
		assert.Nil(t, rm.Commit())
		assert.False(t, rm.ShouldCommit())

		_, err = rm.Write(context.Background(), "second\n")
		assert.Nil(t, err)
		assert.False(t, rm.ShouldCommit())
		assert.Nil(t, rm.Close())

		assert.ElementsMatch(t, []string{"test_archive_00000.jsonl", "test_archive_00001.jsonl"}, listKeys(t, memBucket))
		assert.Equal(t, first, readObject(t, memBucket, "test_archive_00000.jsonl"))
		assert.Equal(t, "second\n", readObject(t, memBucket, "test_archive_00001.jsonl"))
	})

	t.Run("CommitWithoutWritesIsNoop", func(t *testing.T) {
		t.Parallel()
		memBucket := memblob.OpenBucket(nil)
		rm, err := NewArchiveWriteManager(NewBlobBucket(memBucket), objectName, maxSize)
		assert.Nil(t, err)
		assert.False(t, rm.ShouldCommit())
		assert.Nil(t, rm.Commit())
		assert.Nil(t, rm.Close())
		assert.Empty(t, listKeys(t, memBucket))
	})

	t.Run("ConcurrentWritesAreAllPersisted", func(t *testing.T) {
		t.Parallel()
		memBucket := memblob.OpenBucket(nil)
		rm, err := NewArchiveWriteManager(NewBlobBucket(memBucket), objectName, 1<<20)
		assert.Nil(t, err)
		lines := generateRandomJSON(64, 20)
		var wg sync.WaitGroup
		for _, line := range lines {
			wg.Add(1)
			go func(str string) {
				defer wg.Done()
				_, writeErr := rm.Write(context.Background(), str+"\n")
				assert.Nil(t, writeErr)
			}(line)
		}
		wg.Wait()
		assert.Nil(t, rm.Close())
		content := readObject(t, memBucket, "test_archive_00000.jsonl")
		for _, line := range lines {
			assert.Contains(t, content, line)
		}
	})

	t.Run("CancelledContextStillCommits", func(t *testing.T) {
		t.Parallel()
		// fileblob refuses to publish on Close if the writer's context is cancelled; the manager must detach it.
		fileBucket, err := fileblob.OpenBucket(t.TempDir(), &fileblob.Options{NoTempDir: true})
		assert.Nil(t, err)
		defer fileBucket.Close()
		rm, err := NewArchiveWriteManager(NewBlobBucket(fileBucket), objectName, maxSize)
		assert.Nil(t, err)

		ctx, cancel := context.WithCancel(context.Background())
		_, err = rm.Write(ctx, "survives-cancel\n")
		assert.Nil(t, err)
		cancel()
		assert.Nil(t, rm.Commit())
		assert.Equal(t, "survives-cancel\n", readObject(t, fileBucket, "test_archive_00000.jsonl"))
	})

	t.Run("WriteError", func(t *testing.T) {
		t.Parallel()
		rm, err := NewArchiveWriteManager(errorBucket{Bucket: NewBlobBucket(memblob.OpenBucket(nil)), errOnWrite: true}, objectName, maxSize)
		assert.Nil(t, err)
		_, err = rm.Write(context.Background(), "line\n")
		assert.ErrorContains(t, err, "error on write")
	})

	t.Run("NewWriterError", func(t *testing.T) {
		t.Parallel()
		rm, err := NewArchiveWriteManager(errorBucket{Bucket: NewBlobBucket(memblob.OpenBucket(nil)), errOnNewWriter: true}, objectName, maxSize)
		assert.Nil(t, err)
		_, err = rm.Write(context.Background(), "line\n")
		assert.ErrorContains(t, err, "error on new writer")
		assert.Nil(t, rm.Commit())
	})

	t.Run("CommitError", func(t *testing.T) {
		t.Parallel()
		rm, err := NewArchiveWriteManager(errorBucket{Bucket: NewBlobBucket(memblob.OpenBucket(nil)), errOnClose: true}, objectName, maxSize)
		assert.Nil(t, err)
		_, err = rm.Write(context.Background(), "line\n")
		assert.Nil(t, err)
		err = rm.Commit()
		assert.ErrorContains(t, err, "test_archive_00000.jsonl")
		assert.ErrorContains(t, err, "error on close")
		// The failed segment is abandoned; the next write starts a fresh one.
		assert.Nil(t, rm.Commit())
		assert.Equal(t, "test_archive_00001.jsonl", rm.segmentObjectName(rm.segment))
	})

	t.Run("NilBucket", func(t *testing.T) {
		t.Parallel()
		_, err := NewArchiveWriteManager(nil, objectName, maxSize)
		assert.NotNil(t, err)
	})
}

func generateRandomJSON(size int64, numLines int) []string {
	jsonData := make([]string, numLines)
	for i := 0; i < numLines; i++ {
		str := make([]rune, size/2)
		for j := range str {
			str[j] = rune('a' + rand.Intn(26))
		}
		jsonData[i] = fmt.Sprintf(`{"line": %d, "data": "%s"}`, i, string(str))
	}
	return jsonData
}
