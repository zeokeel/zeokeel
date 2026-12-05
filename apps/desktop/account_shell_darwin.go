//go:build darwin

package main

import (
	"context"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"time"
)

// directoryAccountShell asks the account directory (getpwuid via `id -P`,
// which prints the master.passwd record name:pw:uid:gid:class:change:expire:
// gecos:home:shell) for uid's login shell.
func directoryAccountShell(uid int) string {
	if uid < 0 {
		return ""
	}
	account, err := user.LookupId(strconv.Itoa(uid))
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/usr/bin/id", "-P", account.Username).Output()
	if err != nil {
		return ""
	}
	return parseMasterPasswdShell(strings.TrimSpace(string(output)), uid)
}
