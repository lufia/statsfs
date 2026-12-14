package fusefs

import (
	"context"
	"syscall"
	"testing"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/m-mizutani/gt"

	"github.com/lufia/statsfs/state"
)

func TestContentNodeCommitsWritesImmediately(t *testing.T) {
	value := "old value\n"
	node := newContentNode(func() string { return value }, func(next string) error {
		value = next
		return nil
	})
	handle, _, errno := node.Open(context.Background(), syscall.O_WRONLY|syscall.O_TRUNC)
	gt.Value(t, errno).Equal(syscall.Errno(0))

	file := handle.(*bufferHandle)
	written, errno := file.Write(context.Background(), []byte("service.name worker\n"), 0)
	gt.Value(t, errno).Equal(syscall.Errno(0))
	gt.Number(t, written).Equal(uint32(len("service.name worker\n")))
	gt.String(t, value).Equal("service.name worker\n")

	gt.Value(t, file.Release(context.Background())).Equal(syscall.Errno(0))
	gt.String(t, value).Equal("service.name worker\n")
	gt.Value(t, file.Release(context.Background())).Equal(syscall.Errno(0))
}

func TestContentNodeReturnsWriteError(t *testing.T) {
	node := newContentNode(func() string { return "" }, func(string) error {
		return state.ErrInvalidInput
	})
	handle, _, errno := node.Open(context.Background(), syscall.O_WRONLY)
	gt.Value(t, errno).Equal(syscall.Errno(0))
	written, errno := handle.(*bufferHandle).Write(context.Background(), []byte("invalid"), 0)
	gt.Value(t, errno).Equal(syscall.EINVAL)
	gt.Number(t, written).Equal(uint32(0))
}

func TestIDHandleReadsOneLineAndClosesOnce(t *testing.T) {
	closed := 0
	handle := &idHandle{
		data: []byte("ctx-1\n"),
		close: func(context.Context) syscall.Errno {
			closed++
			return 0
		},
	}
	buffer := make([]byte, 32)
	result, errno := handle.Read(context.Background(), buffer, 0)
	gt.Value(t, errno).Equal(syscall.Errno(0))
	data, errno := result.Bytes(buffer)
	gt.Value(t, errno).Equal(syscall.Errno(0))
	gt.Value(t, string(data)).Equal("ctx-1\n")

	gt.Value(t, handle.Release(context.Background())).Equal(syscall.Errno(0))
	gt.Value(t, handle.Release(context.Background())).Equal(syscall.Errno(0))
	gt.Number(t, closed).Equal(1)
}

var _ = (fs.FileReader)((*idHandle)(nil))
var _ = (fs.FileReleaser)((*idHandle)(nil))
var _ = (fs.FileReader)((*bufferHandle)(nil))
var _ = (fs.FileWriter)((*bufferHandle)(nil))
var _ = (fs.FileReleaser)((*bufferHandle)(nil))
