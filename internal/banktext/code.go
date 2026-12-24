package banktext

// MaxCodeCharacters bounds an error code, which goes into logs and
// comparisons. It is the limit of monobank-rs.
const MaxCodeCharacters = 512

// Code returns s, an error code the bank sent, cut to its first
// [MaxCodeCharacters] characters.
func Code(s string) string { return First(s, MaxCodeCharacters) }
