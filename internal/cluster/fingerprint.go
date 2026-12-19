package cluster

import (
	"encoding/binary"
	"hash/fnv"
	"math"
	"math/bits"
	"strings"
)

const defaultMinHashCount = 32

// Shingles builds deduplicated k-word shingles from ordered non-stopword tokens.
// For short texts with fewer than k tokens, it falls back to 2-grams and then unigrams.
func Shingles(text string, k int) []string {
	tokens := tokenizeOrdered(StripWireDateline(text))
	if len(tokens) == 0 {
		return nil
	}
	if k <= 0 {
		k = 3
	}
	if len(tokens) < k {
		if k > 2 && len(tokens) >= 2 {
			k = 2
		} else {
			k = 1
		}
	}
	count := len(tokens) - k + 1
	seen := make(map[string]struct{}, count)
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		shingle := strings.Join(tokens[i:i+k], " ")
		if _, ok := seen[shingle]; ok {
			continue
		}
		seen[shingle] = struct{}{}
		out = append(out, shingle)
	}
	return out
}

// ComputeSimHash calculates a 64-bit FNV-1a SimHash fingerprint over 3-word shingles.
func ComputeSimHash(text string) int64 {
	shingles := Shingles(text, 3)
	if len(shingles) == 0 {
		return 0
	}
	var weights [64]int
	for _, s := range shingles {
		h := fnv64a(s)
		for bit := 0; bit < 64; bit++ {
			if (h>>uint(bit))&1 == 1 {
				weights[bit]++
			} else {
				weights[bit]--
			}
		}
	}
	var fp uint64
	for bit := 0; bit < 64; bit++ {
		if weights[bit] > 0 {
			fp |= 1 << uint(bit)
		}
	}
	return int64(fp)
}

// HammingDistance returns the number of differing bits between two 64-bit SimHash values.
func HammingDistance(a, b int64) int {
	return bits.OnesCount64(uint64(a) ^ uint64(b))
}

// ComputeMinHash returns numHashes little-endian uint32 MinHash signature values.
// When numHashes <= 0, it defaults to 32 hashes (128 bytes).
func ComputeMinHash(text string, numHashes int) []byte {
	if numHashes <= 0 {
		numHashes = defaultMinHashCount
	}
	shingles := Shingles(text, 3)
	if len(shingles) == 0 {
		return nil
	}
	baseHashes := make([]uint64, len(shingles))
	for i, s := range shingles {
		baseHashes[i] = fnv64a(s)
	}

	out := make([]byte, numHashes*4)
	for i := 0; i < numHashes; i++ {
		salt := splitMix64(uint64(i) + 1)
		minVal := uint32(math.MaxUint32)
		for _, bh := range baseHashes {
			v := uint32(splitMix64(bh ^ salt))
			if v < minVal {
				minVal = v
			}
		}
		binary.LittleEndian.PutUint32(out[i*4:(i+1)*4], minVal)
	}
	return out
}

// MinHashSimilarity estimates Jaccard similarity as the fraction of matching uint32 MinHash slots.
func MinHashSimilarity(a, b []byte) float64 {
	if len(a) == 0 || len(b) == 0 || len(a) != len(b) || len(a)%4 != 0 {
		return 0.0
	}
	n := len(a) / 4
	matches := 0
	for i := 0; i < n; i++ {
		if binary.LittleEndian.Uint32(a[i*4:]) == binary.LittleEndian.Uint32(b[i*4:]) {
			matches++
		}
	}
	return float64(matches) / float64(n)
}

// IsWireReprint determines whether candidateText matches existingText as a wire reprint.
// Both texts must contain at least 8 non-stopword tokens, and must match within maxHamming
// SimHash bits and either MinHashSimilarity >= minSim or token Jaccard >= 0.80.
func IsWireReprint(
	candidateText string,
	candidateSimHash int64,
	candidateMinHash []byte,
	existingText string,
	existingSimHash int64,
	existingMinHash []byte,
	maxHamming int,
	minSim float64,
) bool {
	candTokens := NormalizeTokens(candidateText)
	existTokens := NormalizeTokens(existingText)
	if len(candTokens) < 8 || len(existTokens) < 8 {
		return false
	}
	if HammingDistance(candidateSimHash, existingSimHash) > maxHamming {
		return false
	}
	if MinHashSimilarity(candidateMinHash, existingMinHash) >= minSim {
		return true
	}
	return Jaccard(candTokens, existTokens) >= 0.80
}

func fnv64a(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

func splitMix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}
