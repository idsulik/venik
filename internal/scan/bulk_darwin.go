package scan

import (
	"encoding/binary"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// getattrlistbulk(2) returns names plus the attributes we need for many
// directory entries in one syscall, instead of one lstat per entry. On APFS
// this is several times faster than readdir+fstatat.

const (
	vREG = 1
	vDIR = 2
)

// Extended common attributes (<sys/attr.h>, <sys/stat.h>). With
// FSOPT_ATTR_CMN_EXTENDED the forkattr field of struct attrlist is
// reinterpreted as a set of ATTR_CMNEXT_* bits; x/sys/unix does not export
// these.
//
// ATTR_CMNEXT_PRIVATESIZE is expensive on APFS (it walks the file's extents;
// requesting it in bulk made scans ~3x slower), so the bulk listing asks only
// for ATTR_CMNEXT_EXT_FLAGS, an inode flag, and the private size is fetched
// per file only when EF_MAY_SHARE_BLOCKS says the file may be a clone.
const (
	attrCmnextPrivateSize = 0x00000008 // off_t: bytes freed immediately if the file were deleted
	attrCmnextExtFlags    = 0x00000200 // u_int64_t: EF_* flags
	fsoptAttrCmnExtended  = 0x00000020 // FSOPT_ATTR_CMN_EXTENDED
	efMayShareBlocks      = 0x00000001 // EF_MAY_SHARE_BLOCKS: may share blocks with another file (clone)
)

var bulkAttrsBase = unix.Attrlist{
	Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
	Commonattr: unix.ATTR_CMN_RETURNED_ATTRS | unix.ATTR_CMN_ERROR | unix.ATTR_CMN_NAME |
		unix.ATTR_CMN_DEVID | unix.ATTR_CMN_OBJTYPE | unix.ATTR_CMN_MODTIME | unix.ATTR_CMN_FILEID,
	Fileattr: unix.ATTR_FILE_LINKCOUNT | unix.ATTR_FILE_TOTALSIZE | unix.ATTR_FILE_ALLOCSIZE,
}

var bulkBufPool = sync.Pool{New: func() any { b := make([]byte, 128<<10); return &b }}

// bulkEntry is one decoded directory entry.
type bulkEntry struct {
	name     string
	err      unix.Errno
	dev      uint64
	objType  uint32
	mtime    int64 // unix seconds
	ino      uint64
	nlink    uint32
	size     int64  // apparent
	alloc    int64  // allocated
	extFlags uint64 // EF_* flags, valid if hasExt
	hasFile  bool   // file attributes were returned
	hasExt   bool   // ATTR_CMNEXT_EXT_FLAGS was returned
}

// readDirBulk calls fn for every entry of the open directory fd. With ext it
// also asks for ATTR_CMNEXT_EXT_FLAGS (to spot possible APFS clones).
// It returns unix.ENOTSUP/EINVAL if the filesystem does not support the
// request; nothing has been emitted in that case, so the caller may retry
// without ext or fall back to readdir+fstatat.
func readDirBulk(fd int, ext bool, fn func(*bulkEntry)) error {
	bp := bulkBufPool.Get().(*[]byte)
	defer bulkBufPool.Put(bp)
	buf := *bp
	attrs := bulkAttrsBase
	var opts uintptr
	if ext {
		attrs.Forkattr = attrCmnextExtFlags
		opts = fsoptAttrCmnExtended
	}
	var e bulkEntry
	for {
		n, _, errno := unix.Syscall6(unix.SYS_GETATTRLISTBULK, uintptr(fd),
			uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), opts, 0)
		if errno != 0 {
			if errno == unix.EINTR {
				continue
			}
			return errno
		}
		if n == 0 {
			return nil
		}
		off := 0
		for i := 0; i < int(n); i++ {
			if off+4 > len(buf) {
				return unix.EIO
			}
			length := int(le.Uint32(buf[off:]))
			if length <= 0 || off+length > len(buf) {
				return unix.EIO
			}
			decodeEntry(buf[off:off+length], &e)
			fn(&e)
			off += length
		}
	}
}

var le = binary.LittleEndian

// decodeEntry parses one record. Fields appear only if their bit is set in
// the returned attribute set, in a fixed order: common, (volume), directory,
// file, then fork/extended-common attributes (see getattrlistbulk(2)).
func decodeEntry(rec []byte, e *bulkEntry) {
	*e = bulkEntry{}
	p := 4 // skip length
	common := le.Uint32(rec[p:])
	fileAttrs := le.Uint32(rec[p+12:])
	extAttrs := le.Uint32(rec[p+16:])
	p += 20 // attribute_set_t: 5 x uint32

	if common&unix.ATTR_CMN_ERROR != 0 {
		e.err = unix.Errno(le.Uint32(rec[p:]))
		p += 4
	}
	if common&unix.ATTR_CMN_NAME != 0 {
		// attrreference_t: offset is relative to the start of this struct;
		// length includes the trailing NUL.
		nameOff := int(int32(le.Uint32(rec[p:])))
		nameLen := int(le.Uint32(rec[p+4:]))
		start := p + nameOff
		if nameLen > 0 && start >= 0 && start+nameLen <= len(rec) {
			e.name = string(rec[start : start+nameLen-1])
		}
		p += 8
	}
	if common&unix.ATTR_CMN_DEVID != 0 {
		e.dev = uint64(le.Uint32(rec[p:]))
		p += 4
	}
	if common&unix.ATTR_CMN_OBJTYPE != 0 {
		e.objType = le.Uint32(rec[p:])
		p += 4
	}
	if common&unix.ATTR_CMN_MODTIME != 0 {
		e.mtime = int64(le.Uint64(rec[p:])) // struct timespec: tv_sec, tv_nsec
		p += 16
	}
	if common&unix.ATTR_CMN_FILEID != 0 {
		e.ino = le.Uint64(rec[p:])
		p += 8
	}
	if fileAttrs&unix.ATTR_FILE_LINKCOUNT != 0 {
		e.nlink = le.Uint32(rec[p:])
		p += 4
		e.hasFile = true
	}
	if fileAttrs&unix.ATTR_FILE_TOTALSIZE != 0 {
		e.size = int64(le.Uint64(rec[p:]))
		p += 8
		e.hasFile = true
	}
	if fileAttrs&unix.ATTR_FILE_ALLOCSIZE != 0 {
		e.alloc = int64(le.Uint64(rec[p:]))
		p += 8
		e.hasFile = true
	}
	if extAttrs&attrCmnextExtFlags != 0 && p+8 <= len(rec) {
		e.extFlags = le.Uint64(rec[p:])
		e.hasExt = true
	}
}

// privateSizeAt returns ATTR_CMNEXT_PRIVATESIZE of name in the open
// directory dirfd (without following symlinks).
func privateSizeAt(dirfd int, name string) (int64, bool) {
	p, err := unix.BytePtrFromString(name)
	if err != nil {
		return 0, false
	}
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_RETURNED_ATTRS,
		Forkattr: attrCmnextPrivateSize}
	var buf [64]byte
	for {
		_, _, errno := unix.Syscall6(unix.SYS_GETATTRLISTAT, uintptr(dirfd), uintptr(unsafe.Pointer(p)),
			uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)),
			uintptr(fsoptAttrCmnExtended|unix.FSOPT_NOFOLLOW))
		if errno == unix.EINTR {
			continue
		}
		if errno != 0 {
			return 0, false
		}
		break
	}
	// u_int32_t length, attribute_set_t (5 x u_int32_t), off_t private size
	if le.Uint32(buf[4+16:])&attrCmnextPrivateSize == 0 {
		return 0, false
	}
	return int64(le.Uint64(buf[24:])), true
}

func (s *Scanner) listBulk(d *dir, fd int, l *listing) bool {
	useBulk := !s.opt.NoBulk
	if useBulk {
		var e entry
		emit := func(b *bulkEntry) {
			if b.name == "" {
				return
			}
			full := joinPath(d.path, b.name)
			if b.err != 0 {
				if b.err != unix.ENOENT {
					s.addErr(full, b.err)
					l.partial = true
				}
				return
			}
			e = entry{name: b.name, isDir: b.objType == vDIR, isReg: b.objType == vREG, dev: b.dev, ino: b.ino, nlink: uint64(b.nlink),
				size: b.alloc, alloc: b.alloc, mtime: b.mtime}
			switch {
			case !b.hasExt:
				// unknown: counted at full size
			case b.extFlags&efMayShareBlocks == 0:
				e.priv, e.privKnown = b.alloc, true // owns all its blocks
			case b.objType == vREG:
				e.priv, e.privKnown = privateSizeAt(fd, b.name) // possible clone: one extra call
			default:
				e.priv, e.privKnown = b.alloc, true
			}
			if s.opt.Apparent {
				e.size = b.size
			}
			if e.isDir {
				// directory inodes: getattrlistbulk has no cheap size; negligible on APFS
				e.size, e.alloc, e.priv, e.privKnown = 0, 0, 0, true
			}
			s.add(d, l, &e, full)
		}
		ext := !s.opt.NoReclaim
		err := readDirBulk(fd, ext, emit)
		if ext && (err == unix.EINVAL || err == unix.ENOTSUP) {
			// The filesystem rejects extended common attributes: retry plain.
			err = readDirBulk(fd, false, emit)
		}
		switch err {
		case nil:
		case unix.ENOTSUP, unix.EINVAL, unix.ENOSYS:
			// Not supported here (e.g. some network filesystems): fall back for
			// this directory. Nothing was emitted because the first call failed.
			useBulk = false
		default:
			s.addErr(d.path, err)
			l.partial = true
		}
	}
	return useBulk
}
