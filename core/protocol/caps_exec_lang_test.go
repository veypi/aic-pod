package protocol

import "testing"

func TestEffectiveExecLangCmd(t *testing.T) {
	if got := (Caps{ExecLang: ExecLangCmd}).EffectiveExecLang(); got != ExecLangCmd {
		t.Fatalf("EffectiveExecLang = %q, want %q", got, ExecLangCmd)
	}
	if got := (Caps{ExecLang: "unknown-dialect"}).EffectiveExecLang(); got != ExecLangVSH {
		t.Fatalf("unknown dialect should default to vsh, got %q", got)
	}
}
