//go:build !linux

package q2

// CardMounted always reports true off Linux, where the app is only built for tests and the "card"
// is a test folder.
func CardMounted() bool { return true }
