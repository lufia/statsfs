package fusefs

import (
	"context"
	"syscall"
	"testing"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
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

func TestLogNodeIsWriteOnlyAndPreservesMessage(t *testing.T) {
	var got string
	node := newLogNode(func(message string) error {
		got = message
		return nil
	})
	_, _, errno := node.Open(context.Background(), syscall.O_RDONLY)
	gt.Value(t, errno).Equal(syscall.EACCES)
	_, _, errno = node.Open(context.Background(), syscall.O_RDWR)
	gt.Value(t, errno).Equal(syscall.EACCES)

	handle, _, errno := node.Open(context.Background(), syscall.O_WRONLY|syscall.O_TRUNC)
	gt.Value(t, errno).Equal(syscall.Errno(0))
	attr := &fuse.AttrOut{}
	gt.Value(t, node.Getattr(context.Background(), nil, attr)).Equal(syscall.Errno(0))
	gt.Value(t, attr.Mode).Equal(uint32(syscall.S_IFREG | 0200))
	setattr := &fuse.SetAttrIn{SetAttrInCommon: fuse.SetAttrInCommon{
		Valid: fuse.FATTR_SIZE,
		Size:  0,
	}}
	gt.Value(t, node.Setattr(context.Background(), nil, setattr, attr)).Equal(syscall.Errno(0))
	file := handle.(*logHandle)
	message := "hello\n"
	written, errno := file.Write(context.Background(), []byte(message), 0)
	gt.Value(t, errno).Equal(syscall.Errno(0))
	gt.Number(t, written).Equal(uint32(len(message)))
	gt.String(t, got).Equal(message)
	gt.Value(t, file.Release(context.Background())).Equal(syscall.Errno(0))
	_, errno = file.Write(context.Background(), []byte("late"), 0)
	gt.Value(t, errno).Equal(syscall.EBADF)
}

var _ = (fs.FileReader)((*idHandle)(nil))
var _ = (fs.FileReleaser)((*idHandle)(nil))
var _ = (fs.FileReader)((*bufferHandle)(nil))
var _ = (fs.FileWriter)((*bufferHandle)(nil))
var _ = (fs.FileReleaser)((*bufferHandle)(nil))
var _ = (fs.FileWriter)((*logHandle)(nil))
var _ = (fs.FileReleaser)((*logHandle)(nil))
