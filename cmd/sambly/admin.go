package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/auth"
	"github.com/buadamlaz/sambly/internal/config"
	"github.com/buadamlaz/sambly/internal/db"
	"github.com/buadamlaz/sambly/internal/httpserver"
	"github.com/buadamlaz/sambly/internal/ratelimit"
	"github.com/buadamlaz/sambly/internal/store"
)

// Exit codes scripts/install.sh relies on.
const (
	exitFailed   = 1
	exitUsage    = 2
	exitBadName  = 3
	exitWeak     = 4
	exitNotAdmin = 5
)

// adminCommand creates the administrator or gives them a new password, from
// the server's own command line:
//
//	sambly --config F admin list
//	sambly --config F admin set NAME    (password: first line of stdin)
//
// An empty password makes a random one and prints it. The service may be
// running meanwhile. A new password ends all sessions and login locks.
func adminCommand(configPath string, args []string, in io.Reader, out, errOut io.Writer) int {
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(errOut, "sambly: "+format+"\n", a...)
		return code
	}
	list := len(args) == 2 && args[0] == "admin" && args[1] == "list"
	if !list && (len(args) != 3 || args[0] != "admin" || args[1] != "set") {
		return fail(exitUsage, "usage: sambly [--config FILE] admin list | admin set NAME")
	}
	// Load would fall back to defaults, and then to another database.
	if _, err := os.Stat(configPath); err != nil {
		return fail(exitFailed, "%v", err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return fail(exitFailed, "%v", err)
	}
	sqlDB, err := db.Open(cfg.Database.Path)
	if err != nil {
		return fail(exitFailed, "%v", err)
	}
	defer sqlDB.Close()
	ctx := context.Background()
	users := store.NewUserRepo(sqlDB)
	names, err := users.Names(ctx)
	if err != nil {
		return fail(exitFailed, "%v", err)
	}
	if list {
		for _, n := range names {
			fmt.Fprintln(out, n)
		}
		return 0
	}

	name := args[2]
	if !httpserver.ValidAdminName(name) {
		return fail(exitBadName, "a name has 3 to 64 letters (a-z), digits, dots, hyphens or underscores")
	}
	if len(names) > 0 && !slices.Contains(names, name) {
		return fail(exitNotAdmin, "the administrator is called %s", strings.Join(names, ", "))
	}
	line, err := bufio.NewReader(io.LimitReader(in, 4096)).ReadString('\n')
	if err != nil && err != io.EOF {
		return fail(exitFailed, "%v", err)
	}
	password := strings.TrimRight(line, "\r\n")
	random := password == ""
	if random {
		password = randomPassword()
	}
	if !httpserver.ValidAdminPassword(password) {
		return fail(exitWeak, "a password has at least 8 characters with an upper case letter, a lower case letter and a special character")
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return fail(exitFailed, "%v", err)
	}

	action := "setup.completed"
	if len(names) == 0 {
		_, err = users.CreateFirst(ctx, name, hash, "admin", cfg.I18n.DefaultLocale)
	} else {
		action = "account.password_changed"
		var u *store.User
		if u, err = users.GetByUsername(ctx, name); err == nil {
			err = users.UpdatePassword(ctx, u.ID, hash)
		}
		if err == nil {
			err = auth.NewManager(sqlDB, time.Hour, time.Hour).DestroyOthers(ctx, "", u.ID)
		}
		if err == nil {
			err = ratelimit.NewLoginLimiter(sqlDB, 1, time.Hour).Forget(ctx)
		}
	}
	if err != nil {
		return fail(exitFailed, "%v", err)
	}
	audit.New(sqlDB).Log(ctx, audit.Entry{Actor: "system", Action: action, Target: name, Result: audit.ResultOK, Detail: "from the server's command line"})
	if random {
		fmt.Fprintln(out, password)
	}
	return 0
}

// randomPassword has 10 characters: letters, digits and at least one special
// character, which is never the first or the last. No characters that are
// easily confused. The login limiter is what makes 10 enough.
func randomPassword() string {
	const lower, upper, digits, special = "abcdefghijkmnpqrstuvwxyz", "ABCDEFGHJKLMNPQRSTUVWXYZ", "23456789", "-_.#!"
	const length = 10
	pick := func(set string) byte {
		for {
			var b [1]byte
			rand.Read(b[:]) // never fails
			if n := int(b[0]); n < 256-256%len(set) {
				return set[n%len(set)]
			}
		}
	}
	for {
		p := make([]byte, length)
		for i := range p {
			set := lower + upper + digits
			if i > 0 && i < length-1 {
				set += special
			}
			p[i] = pick(set)
		}
		s := string(p)
		if strings.ContainsAny(s, lower) && strings.ContainsAny(s, upper) && strings.ContainsAny(s, digits) && strings.ContainsAny(s, special) {
			return s
		}
	}
}
