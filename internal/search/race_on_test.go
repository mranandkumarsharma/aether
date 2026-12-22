//go:build race

package search

// raceOn says the race detector is on, which makes building graphs about
// twenty times slower: tests then use smaller ones.
const raceOn = true
