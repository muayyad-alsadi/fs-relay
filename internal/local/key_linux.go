package local

// storedRel returns rel. A Linux volume stores each name as it is
// spelled, so the request spelling is the key of the inode map.
func storedRel(rel, _ string) string {
	return rel
}

// storedPath returns rel; see storedRel.
func (t *Tree) storedPath(_, rel string) string {
	return rel
}
