// Package blake3 is the BLAKE3 hash function, default 32-byte output, hash
// mode only. Portable code after the specification's reference version.
package blake3

import (
	"encoding/binary"
	"math/bits"
)

const (
	chunkLen   = 1024
	blockLen   = 64
	chunkStart = 1 << 0
	chunkEnd   = 1 << 1
	parent     = 1 << 2
	root       = 1 << 3
)

var iv = [8]uint32{0x6A09E667, 0xBB67AE85, 0x3C6EF372, 0xA54FF53A, 0x510E527F, 0x9B05688C, 0x1F83D9AB, 0x5BE0CD19}

var permutation = [16]int{2, 6, 3, 10, 7, 0, 4, 13, 1, 11, 12, 5, 9, 14, 15, 8}

func g(s *[16]uint32, a, b, c, d int, x, y uint32) {
	s[a] += s[b] + x
	s[d] = bits.RotateLeft32(s[d]^s[a], -16)
	s[c] += s[d]
	s[b] = bits.RotateLeft32(s[b]^s[c], -12)
	s[a] += s[b] + y
	s[d] = bits.RotateLeft32(s[d]^s[a], -8)
	s[c] += s[d]
	s[b] = bits.RotateLeft32(s[b]^s[c], -7)
}

func compress(cv [8]uint32, m [16]uint32, counter uint64, n, flags uint32) [8]uint32 {
	s := [16]uint32{
		cv[0], cv[1], cv[2], cv[3], cv[4], cv[5], cv[6], cv[7],
		iv[0], iv[1], iv[2], iv[3], uint32(counter), uint32(counter >> 32), n, flags,
	}
	for r := range 7 {
		g(&s, 0, 4, 8, 12, m[0], m[1])
		g(&s, 1, 5, 9, 13, m[2], m[3])
		g(&s, 2, 6, 10, 14, m[4], m[5])
		g(&s, 3, 7, 11, 15, m[6], m[7])
		g(&s, 0, 5, 10, 15, m[8], m[9])
		g(&s, 1, 6, 11, 12, m[10], m[11])
		g(&s, 2, 7, 8, 13, m[12], m[13])
		g(&s, 3, 4, 9, 14, m[14], m[15])
		if r < 6 {
			var p [16]uint32
			for i, j := range permutation {
				p[i] = m[j]
			}
			m = p
		}
	}
	var out [8]uint32
	for i := range out {
		out[i] = s[i] ^ s[i+8]
	}
	return out
}

func words(block []byte) [16]uint32 {
	var buf [blockLen]byte
	copy(buf[:], block)
	var m [16]uint32
	for i := range m {
		m[i] = binary.LittleEndian.Uint32(buf[4*i:])
	}
	return m
}

// node is a compression not yet run, so the root can add its flag.
type node struct {
	cv      [8]uint32
	block   [16]uint32
	counter uint64
	n       uint32
	flags   uint32
}

func (o node) chain(extra uint32) [8]uint32 {
	return compress(o.cv, o.block, o.counter, o.n, o.flags|extra)
}

func chunk(data []byte, counter uint64) node {
	cv := iv
	flags := uint32(chunkStart)
	for len(data) > blockLen {
		cv = compress(cv, words(data[:blockLen]), counter, blockLen, flags)
		data = data[blockLen:]
		flags = 0
	}
	return node{cv: cv, block: words(data), counter: counter, n: uint32(len(data)), flags: flags | chunkEnd}
}

// subtree hashes data, which starts at chunk index first; the left side
// takes the largest power of two chunks that leaves the right non-empty.
func subtree(data []byte, first uint64) node {
	chunks := max((len(data)+chunkLen-1)/chunkLen, 1)
	if chunks == 1 {
		return chunk(data, first)
	}
	left := 1 << (bits.Len(uint(chunks-1)) - 1)
	l := subtree(data[:left*chunkLen], first).chain(0)
	r := subtree(data[left*chunkLen:], first+uint64(left)).chain(0)
	var m [16]uint32
	copy(m[:8], l[:])
	copy(m[8:], r[:])
	return node{cv: iv, block: m, n: blockLen, flags: parent}
}

// Sum256 returns the 32-byte BLAKE3 hash of data.
func Sum256(data []byte) [32]byte {
	h := subtree(data, 0).chain(root)
	var out [32]byte
	for i, w := range h {
		binary.LittleEndian.PutUint32(out[4*i:], w)
	}
	return out
}
