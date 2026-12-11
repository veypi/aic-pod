package interact

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/veypi/aic-pod/core/cfg"
)

// Selection 是交互层的选择记忆（~/.aic/agent.json）：只存 id，**不含凭据**。
type Selection struct {
	AgentID   string `json:"agent_id"`
	SessionID string `json:"session_id"`
}

func selectionPath() (string, error) {
	dir, err := cfg.StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "agent.json"), nil
}

func loadSelection() Selection {
	p, err := selectionPath()
	if err != nil {
		return Selection{}
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return Selection{}
	}
	var s Selection
	if err := json.Unmarshal(b, &s); err != nil {
		return Selection{}
	}
	return s
}

// saveSelection 原子写（tmp + rename）；失败静默——记忆是便利设施，不阻断会话。
func saveSelection(s Selection) {
	p, err := selectionPath()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	b, err := json.Marshal(s)
	if err != nil {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, p)
}
