package search

// LimitFiles lowers how many files one source indexes, for tests.
func (ix *Indexer) LimitFiles(n int) { ix.most = n }
