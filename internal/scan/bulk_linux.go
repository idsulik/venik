package scan

// Linux uses readdir + fstatat. Allocated blocks are not a measurement of
// private extents (reflinks, snapshots and hard links may retain them).
func (s *Scanner) listBulk(_ *dir, _ int, _ *listing) bool { return false }
