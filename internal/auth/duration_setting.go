package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// parseDurationSetting 解析时长设置：JSON 字符串（Go duration，如 "8h"）或秒数。必须为正。
func parseDurationSetting(raw json.RawMessage) (time.Duration, error) {
	var d time.Duration
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		v, err := time.ParseDuration(s)
		if err != nil {
			return 0, fmt.Errorf("时长 %q 不合法: %w", s, err)
		}
		d = v
	} else {
		var n json.Number
		if err := json.Unmarshal(raw, &n); err != nil {
			return 0, fmt.Errorf("时长设置必须是字符串或秒数")
		}
		secs, err := strconv.ParseInt(n.String(), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("时长设置必须是整数秒")
		}
		d = time.Duration(secs) * time.Second
	}
	if d <= 0 {
		return 0, errors.New("时长必须为正")
	}
	return d, nil
}
