// Package treeacl checks and adds the access a share grants on what is
// already inside its folder (owner, 2027-01-02). It only ever adds: nobody
// loses access, and nobody the share doesn't name gains any. Everything is
// done on open files below the share's folder, so a link, another dataset
// or a disk mounted inside is never entered, whoever changes the tree
// meanwhile.
package treeacl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
)

// The tags of a POSIX ACL entry, as the kernel stores them.
const (
	tagUserObj  = 0x01
	tagUser     = 0x02
	tagGroupObj = 0x04
	tagGroup    = 0x08
	tagMask     = 0x10
	tagOther    = 0x20
	noID        = 0xffffffff
)

type entry struct {
	tag, perm uint16
	id        uint32
}

type acl []entry

var errACL = errors.New("an ACL Packrat can't read")

func parseACL(b []byte) (acl, error) {
	if len(b) < 4 || (len(b)-4)%8 != 0 || binary.LittleEndian.Uint32(b) != 2 {
		return nil, errACL
	}
	var a acl
	for b = b[4:]; len(b) > 0; b = b[8:] {
		a = append(a, entry{binary.LittleEndian.Uint16(b), binary.LittleEndian.Uint16(b[2:]), binary.LittleEndian.Uint32(b[4:])})
	}
	return a, nil
}

// bytes is the ACL as the kernel takes it: entries in order of tag and ID.
func (a acl) bytes() []byte {
	a = slices.Clone(a)
	slices.SortFunc(a, func(x, y entry) int {
		if x.tag != y.tag {
			return int(x.tag) - int(y.tag)
		}
		if x.id < y.id {
			return -1
		}
		return 1
	})
	b := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range a {
		b = binary.LittleEndian.AppendUint16(b, e.tag)
		b = binary.LittleEndian.AppendUint16(b, e.perm)
		b = binary.LittleEndian.AppendUint32(b, e.id)
	}
	return b
}

// modeACL is the ACL a file without one has: its mode.
func modeACL(mode uint32) acl {
	return acl{{tagUserObj, uint16(mode >> 6 & 7), noID}, {tagGroupObj, uint16(mode >> 3 & 7), noID}, {tagOther, uint16(mode & 7), noID}}
}

func (a acl) find(tag uint16, id uint32) int {
	return slices.IndexFunc(a, func(e entry) bool { return e.tag == tag && (e.id == id || (tag != tagUser && tag != tagGroup)) })
}

func (a acl) perm(tag uint16) uint16 {
	if i := a.find(tag, noID); i >= 0 {
		return a[i].perm
	}
	return 0
}

// mask is what limits named users and every group (7: nothing does).
func (a acl) mask() uint16 {
	if i := a.find(tagMask, noID); i >= 0 {
		return a[i].perm
	}
	return 7
}

// Who is a user or a group the share gives access.
type Who struct {
	Name  string `json:"name"` // as in the share's access: robin, @family
	Group bool   `json:"group,omitempty"`
	ID    uint32 `json:"id"`
	// Groups a user is in
	Groups []uint32 `json:"groups,omitempty"`
	Write  bool     `json:"write,omitempty"`
}

// Want is the access a share grants.
type Want struct {
	Who []Who `json:"who,omitempty"`
	// Everyone: "", "r" or "rw"
	Everyone string `json:"everyone,omitempty"`
}

func bits(write, dir bool) uint16 {
	b := uint16(4)
	if write {
		b |= 2
	}
	if dir {
		b |= 1
	}
	return b
}

// has is what w may do here now, as the kernel decides it. gid is the
// group the file belongs to.
func (a acl) has(w Who, gid uint32) uint16 {
	if !w.Group {
		if i := a.find(tagUser, w.ID); i >= 0 {
			return a[i].perm & a.mask()
		}
	}
	in := func(g uint32) bool {
		if w.Group {
			return g == w.ID
		}
		return slices.Contains(w.Groups, g)
	}
	got, any := uint16(0), false
	for _, e := range a {
		if (e.tag == tagGroupObj && in(gid)) || (e.tag == tagGroup && in(e.id)) {
			got, any = got|e.perm&a.mask(), true
		}
	}
	if any {
		return got
	}
	return a.perm(tagOther)
}

// lets reports whether w may do all of need here. In groups, one entry has
// to allow all of it, as for the kernel.
func (a acl) lets(w Who, gid uint32, need uint16) bool {
	have := a.has(w, gid)
	if have&need != need || w.Group || a.find(tagUser, w.ID) >= 0 {
		return have&need == need
	}
	any := false
	for _, e := range a {
		if (e.tag == tagGroupObj && slices.Contains(w.Groups, gid)) || (e.tag == tagGroup && slices.Contains(w.Groups, e.id)) {
			if any = true; e.perm&a.mask()&need == need {
				return true
			}
		}
	}
	return !any // none of the groups is here: the others' bits, as has says
}

// node is a file or folder as it is now.
type node struct {
	dir         bool
	mode        uint32
	uid, gid    uint32
	access, def acl // def: nil when the folder has none
}

// refused are those of the share this node doesn't let in as it says. The
// owner of a file isn't among them: what they took from themselves (a
// read-only file) is theirs to give back.
func (n *node) refused(want Want) []string {
	var out []string
	for _, w := range want.Who {
		need := bits(w.Write, n.dir)
		ok := true
		if w.Group || w.ID != n.uid {
			ok = n.access.lets(w, n.gid, need)
		} else if n.dir {
			ok = n.access.perm(tagUserObj)&need == need
		}
		if !ok {
			out = append(out, w.Name)
		}
	}
	if want.Everyone != "" {
		if need := bits(want.Everyone == "rw", n.dir); n.access.perm(tagOther)&need != need {
			out = append(out, "everyone")
		}
	}
	return out
}

// inherits reports whether what is made in this folder gets the share's
// access.
func (n *node) inherits(want Want) bool {
	if n.def == nil {
		return false
	}
	for _, w := range want.Who {
		if !n.def.lets(w, n.gid, bits(w.Write, true)) {
			return false
		}
	}
	need := uint16(0)
	if want.Everyone != "" {
		need = bits(want.Everyone == "rw", true)
	}
	return n.def.perm(tagOther)&need == need
}

// add returns a with the share's access added. What anybody has now, they
// keep, and no more: raising the mask would wake up what it held back, so
// those entries are cut to what they really gave first.
func (a acl) add(want Want, n *node, x uint16, owner bool) acl {
	out, mask := slices.Clone(a), a.mask()
	for i, e := range out {
		if e.tag == tagUser || e.tag == tagGroup || e.tag == tagGroupObj {
			out[i].perm = e.perm & mask
		}
	}
	set := func(tag uint16, id uint32, perm uint16) {
		if i := out.find(tag, id); i >= 0 {
			out[i].perm |= perm
		} else {
			out = append(out, entry{tag, perm, id})
		}
	}
	for _, w := range want.Who {
		need := bits(w.Write, n.dir) | x
		switch {
		case w.Group:
			set(tagGroup, w.ID, need|a.has(w, n.gid))
		case owner && w.ID == n.uid:
			if n.dir {
				set(tagUserObj, noID, need)
			}
		default:
			set(tagUser, w.ID, need|a.has(w, n.gid))
		}
	}
	if want.Everyone != "" {
		need := bits(want.Everyone == "rw", n.dir) | x
		set(tagOther, noID, need)
		// Everyone includes the group it belongs to, unless the share says
		// something else about that group.
		if !slices.ContainsFunc(want.Who, func(w Who) bool { return w.Group && w.ID == n.gid }) {
			set(tagGroupObj, noID, need)
		}
	}
	top := uint16(0)
	named := false
	for _, e := range out {
		if e.tag == tagUser || e.tag == tagGroup || e.tag == tagGroupObj {
			top |= e.perm
		}
		named = named || e.tag == tagUser || e.tag == tagGroup
	}
	if i := out.find(tagMask, noID); i >= 0 {
		out[i].perm = top
	} else if named {
		out = append(out, entry{tagMask, top, noID})
	}
	return out
}

// fix is the ACLs the node should have; changed is false when it's fine.
func (n *node) fix(want Want) (access, def acl, changed bool) {
	access, def = n.access, n.def
	if len(n.refused(want)) > 0 {
		x := uint16(0)
		if n.access.perm(tagUserObj)&1 != 0 {
			x = 1 // a program stays one for everybody
		}
		access, changed = n.access.add(want, n, x, true), true
	}
	if n.dir && !n.inherits(want) {
		base := n.def
		if base == nil {
			// as the folder is now, without the names it has
			base = acl{{tagUserObj, 7, noID}, {tagGroupObj, n.access.perm(tagGroupObj) & n.access.mask(), noID}, {tagOther, n.access.perm(tagOther), noID}}
		}
		def, changed = base.add(want, n, 1, false), true
	}
	return access, def, changed
}

// Entries is the access as setfacl writes it, for folders or for files.
func (w Want) Entries(dir bool) string {
	s := ""
	rwx := func(write bool) string {
		p := "r"
		if write {
			p += "w"
		} else if dir {
			p += "-"
		}
		if dir {
			p += "x"
		}
		return p
	}
	for _, p := range w.Who {
		k, name := "u", p.Name
		if p.Group {
			k, name = "g", p.Name[1:]
		}
		s += fmt.Sprintf(",%s:%s:%s", k, name, rwx(p.Write))
	}
	if w.Everyone != "" {
		s += ",o::" + rwx(w.Everyone == "rw")
	}
	if s == "" {
		return ""
	}
	return s[1:]
}
