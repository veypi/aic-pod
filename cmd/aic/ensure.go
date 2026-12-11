package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/creds"
)

// runEnsure 从登录会话派生设备凭据并写回 config.yaml（core/creds 唯一落盘）。
//
// 输入走 stdin（JSON：access_token + device_uuid + client_*）——access token 与
// 设备凭证都不进 argv/env/日志；输出只给 host_id 与 reused，不回显凭证本体。
// 桌面壳用它替代自己直接调 /api/nc/ensure + 本地保存设备凭证的两步。
func runEnsure() error {
	b, err := readStdin()
	if err != nil {
		return err
	}
	var in struct {
		AccessToken string `json:"access_token"`
		DeviceUUID  string `json:"device_uuid"`
		ClientID    string `json:"client_id"`
		ClientName  string `json:"client_name"`
		ClientType  string `json:"client_type"`
		ClientOS    string `json:"client_os"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.AccessToken) == "" {
		return errors.New("缺少 access_token（先登录）")
	}
	res, err := creds.Ensure(context.Background(), cfg.Global.Host, creds.EnsureRequest{
		AccessToken: in.AccessToken,
		DeviceUUID:  in.DeviceUUID,
		ClientID:    in.ClientID,
		ClientName:  in.ClientName,
		ClientType:  in.ClientType,
		ClientOS:    in.ClientOS,
	})
	if err != nil {
		return err
	}
	return writeJSON(res)
}
