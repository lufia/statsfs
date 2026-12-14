package fusefs

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"

	"github.com/lufia/statsfs/state"
)

type Root struct {
	fs.Inode

	manager *state.Manager
	mu      sync.Mutex
	nodes   map[string]*fs.Inode
}

func NewRoot(manager *state.Manager) *Root {
	return &Root{manager: manager, nodes: make(map[string]*fs.Inode)}
}

func Mount(mountpoint string, root *Root) (*fuse.Server, error) {
	noCache := time.Duration(0)
	return fs.Mount(mountpoint, root, &fs.Options{
		EntryTimeout: &noCache,
		AttrTimeout:  &noCache,
	})
}

func (r *Root) OnAdd(ctx context.Context) {
	attr := r.NewPersistentInode(ctx, newContentNode(
		r.manager.ResourceAttributes,
		r.manager.AppendResourceAttributes,
	), fs.StableAttr{Mode: syscall.S_IFREG})
	r.AddChild("attr", attr, false)

	clone := r.NewPersistentInode(ctx, &cloneNode{root: r}, fs.StableAttr{Mode: syscall.S_IFREG})
	r.AddChild("clone", clone, false)
}

func (r *Root) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Mode = syscall.S_IFDIR | 0755
	return 0
}

func (r *Root) addContext(ctx context.Context, current *state.Context) error {
	node := &contextNode{root: r, current: current}
	inode := r.NewPersistentInode(ctx, node, fs.StableAttr{Mode: syscall.S_IFDIR})
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.nodes[current.ID()]; exists {
		return fmt.Errorf("context %q already exists", current.ID())
	}
	if !r.AddChild(current.ID(), inode, false) {
		return fmt.Errorf("cannot add context %q to filesystem", current.ID())
	}
	r.nodes[current.ID()] = inode
	return nil
}

func (r *Root) removeContext(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.nodes, id)
	r.RmChild(id)
}

type contextNode struct {
	fs.Inode

	root    *Root
	current *state.Context
}

func (n *contextNode) OnAdd(ctx context.Context) {
	attr := n.NewPersistentInode(ctx, newContentNode(
		n.current.Attributes,
		n.current.AppendAttributes,
	), fs.StableAttr{Mode: syscall.S_IFREG})
	n.AddChild("attr", attr, false)

	traceNode := n.NewPersistentInode(ctx, &traceNode{root: n.root, parent: n.current},
		fs.StableAttr{Mode: syscall.S_IFREG})
	n.AddChild("trace", traceNode, false)

	traceCtl := n.NewPersistentInode(ctx, newContentNode(
		n.current.TraceControl,
		n.current.WriteTraceControl,
	), fs.StableAttr{Mode: syscall.S_IFREG})
	n.AddChild("tracectl", traceCtl, false)
}

func (n *contextNode) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Mode = syscall.S_IFDIR | 0755
	return 0
}

type cloneNode struct {
	fs.Inode
	root *Root
}

func (n *cloneNode) Open(ctx context.Context, _ uint32) (fs.FileHandle, uint32, syscall.Errno) {
	current, err := n.root.manager.NewRoot()
	if err != nil {
		return nil, 0, toErrno(err)
	}
	if err := n.root.addContext(ctx, current); err != nil {
		_ = current.Close(ctx)
		return nil, 0, syscall.EIO
	}
	return &idHandle{
		data: []byte(current.ID() + "\n"),
		close: func(ctx context.Context) syscall.Errno {
			err := current.Close(ctx)
			n.root.removeContext(current.ID())
			return toErrno(err)
		},
	}, fuse.FOPEN_DIRECT_IO, 0
}

func (n *cloneNode) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Mode = syscall.S_IFREG | 0644
	return 0
}

type traceNode struct {
	fs.Inode
	root   *Root
	parent *state.Context
}

func (n *traceNode) Open(ctx context.Context, _ uint32) (fs.FileHandle, uint32, syscall.Errno) {
	current, err := n.parent.StartChild()
	if err != nil {
		return nil, 0, toErrno(err)
	}
	if err := n.root.addContext(ctx, current); err != nil {
		_ = current.Close(ctx)
		return nil, 0, syscall.EIO
	}
	return &idHandle{
		data: []byte(current.ID() + "\n"),
		close: func(ctx context.Context) syscall.Errno {
			err := current.Close(ctx)
			n.root.removeContext(current.ID())
			return toErrno(err)
		},
	}, fuse.FOPEN_DIRECT_IO, 0
}

func (n *traceNode) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Mode = syscall.S_IFREG | 0644
	return 0
}

type contentNode struct {
	fs.Inode

	read    func() string
	replace func(string) error
}

func newContentNode(read func() string, replace func(string) error) *contentNode {
	return &contentNode{read: read, replace: replace}
}

func (n *contentNode) Open(_ context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	access := flags & syscall.O_ACCMODE
	readable := access == syscall.O_RDONLY || access == syscall.O_RDWR
	writable := access == syscall.O_WRONLY || access == syscall.O_RDWR

	data := []byte(n.read())
	return &bufferHandle{
		data:     data,
		readable: readable,
		writable: writable,
		replace:  n.replace,
	}, fuse.FOPEN_DIRECT_IO, 0
}

func (n *contentNode) Setattr(ctx context.Context, fh fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	size, ok := in.GetSize()
	if !ok || size != 0 {
		return syscall.EOPNOTSUPP
	}
	return n.Getattr(ctx, fh, out)
}

func (n *contentNode) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Mode = syscall.S_IFREG | 0644
	out.Size = uint64(len(n.read()))
	return 0
}

type idHandle struct {
	data      []byte
	close     func(context.Context) syscall.Errno
	closeOnce sync.Once
	closeErr  syscall.Errno
}

func (h *idHandle) Read(_ context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	return readData(h.data, dest, off)
}

func (h *idHandle) Release(_ context.Context) syscall.Errno {
	h.closeOnce.Do(func() {
		if h.close != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			h.closeErr = h.close(ctx)
			if h.closeErr != 0 {
				log.Printf("otelfs: closing context: %v", h.closeErr)
			}
		}
	})
	return h.closeErr
}

type bufferHandle struct {
	mu       sync.Mutex
	data     []byte
	readable bool
	writable bool
	replace  func(string) error
	closed   bool
}

func (h *bufferHandle) Read(_ context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, syscall.EBADF
	}
	if !h.readable {
		return nil, syscall.EBADF
	}
	return readData(h.data, dest, off)
}

func (h *bufferHandle) Write(_ context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || !h.writable {
		return 0, syscall.EBADF
	}
	if off < 0 {
		return 0, syscall.EINVAL
	}
	if err := h.replace(string(data)); err != nil {
		return 0, toErrno(err)
	}
	return uint32(len(data)), 0
}

func (h *bufferHandle) Release(_ context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0
	}
	h.closed = true
	return 0
}

func readData(data, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if off < 0 {
		return nil, syscall.EINVAL
	}
	if off >= int64(len(data)) {
		return fuse.ReadResultData(nil), 0
	}
	n := copy(dest, data[int(off):])
	return fuse.ReadResultData(dest[:n]), 0
}

func toErrno(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	if errors.Is(err, state.ErrInvalidInput) {
		return syscall.EINVAL
	}
	if errors.Is(err, state.ErrClosed) {
		return syscall.ENOENT
	}
	return syscall.EIO
}
