//go:build aic_desktop && (darwin || linux)

package nearby

func newBLEPairer() blePairer { return nil }
