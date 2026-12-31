package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"reflect"
	"strings"
)

// Changed names the settings that differ between the file at path and running,
// which the program started with: "filesystem.allowed_dirs". An error means
// that Sambly would not start with the file as it is now.
func Changed(running *Config, path string) ([]string, error) {
	next, err := Load(path)
	if err != nil {
		return nil, err
	}
	var names []string
	a, b := reflect.ValueOf(*running), reflect.ValueOf(*next)
	for i := range a.NumField() {
		group := a.Type().Field(i)
		for j := range group.Type.NumField() {
			field := group.Type.Field(j)
			x, y := a.Field(i).Field(j), b.Field(i).Field(j)
			if field.Name == "SupportedLocales" || reflect.DeepEqual(x.Interface(), y.Interface()) || (x.Kind() == reflect.Slice && x.Len()+y.Len() == 0) {
				continue
			}
			names = append(names, group.Tag.Get("yaml")+"."+field.Tag.Get("yaml"))
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	// Without its file Sambly would start with the defaults, which nobody
	// means who had one.
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("config: %s is missing", path)
	}
	// Another port has to be free. The same one is taken by Sambly itself.
	_, was, _ := net.SplitHostPort(running.Server.Listen)
	if _, is, err := net.SplitHostPort(next.Server.Listen); err != nil {
		return nil, fmt.Errorf("config: server.listen: %w", err)
	} else if is != was {
		l, err := net.Listen("tcp", next.Server.Listen)
		if err != nil {
			return nil, fmt.Errorf("config: server.listen: %s", strings.TrimPrefix(err.Error(), "listen tcp "))
		}
		l.Close()
	}
	return names, nil
}
