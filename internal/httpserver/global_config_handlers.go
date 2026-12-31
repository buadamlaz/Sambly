package httpserver

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/samba"
)

// netbiosPattern matches what Samba/NetBIOS actually accepts for a
// workgroup or machine name: letters, digits, dot, underscore and
// hyphen, up to the 15-character NetBIOS limit. Rejecting anything
// else here -- rather than letting testparm be the only backstop --
// keeps garbage out of a directive testparm itself parses leniently.
var netbiosPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,14}$`)

// hostsListPattern matches Samba's own grammar for a space/comma
// separated list of hosts, networks, CIDR ranges and the "EXCEPT"
// keyword (used by both "interfaces", where names may have wildcards, and
// "hosts allow") -- loose enough for real-world entries, tight enough to
// reject shell/format metacharacters that have no business in either
// directive. checkNetwork looks at what the entries mean.
var hostsListPattern = regexp.MustCompile(`^[A-Za-z0-9.:*?](?:[A-Za-z0-9 ,._:/*?-])*$`)

// globalEnumAllowed mirrors settingsAllowed's closed-set approach, for the
// handful of [global] directives that only ever take one of a few values.
// An empty string is always accepted too -- it means "remove the
// directive, fall back to Samba's own built-in default" (see
// samba.ApplySetGlobalDirectives).
var globalEnumAllowed = map[string]map[string]bool{
	"min_protocol":   {"": true, "SMB2": true, "SMB3_00": true, "SMB3_11": true},
	"server_signing": {"": true, "mandatory": true},
	"smb_encrypt":    {"": true, "off": true, "desired": true, "required": true},
	"log_level":      {"": true, "0": true, "1": true, "2": true, "3": true},
}

// globalConfigRequest is a partial update: a nil field means "leave this
// directive untouched," so Settings > Service, Security and Logging can
// each PUT only the fields their own tab owns without clobbering the
// others' -- exactly like handleUpdateSettings accepting a subset of
// keys.
type globalConfigRequest struct {
	Workgroup    *string `json:"workgroup"`
	NetbiosName  *string `json:"netbios_name"`
	ServerString *string `json:"server_string"`
	Netbios      *bool   `json:"netbios"`

	MinProtocol       *string `json:"min_protocol"`
	ServerSigning     *string `json:"server_signing"`
	SmbEncrypt        *string `json:"smb_encrypt"`
	RestrictAnonymous *bool   `json:"restrict_anonymous"`

	Interfaces         *string `json:"interfaces"`
	HostsAllow         *string `json:"hosts_allow"`
	BindInterfacesOnly *bool   `json:"bind_interfaces_only"`

	LogLevel   *string `json:"log_level"`
	MaxLogSize *string `json:"max_log_size"`
	FullAudit  *bool   `json:"full_audit"`
}

// cleanGlobalText rejects a value smb.conf could never represent as a
// single directive line -- the same guard shareRequest.validate already
// applies to a share's own comment field.
func cleanGlobalText(v *string) (string, bool) {
	val := strings.TrimSpace(*v)
	if !confText(val) || len(val) > 200 {
		return "", false
	}
	return val, true
}

// directives builds the ordered list of [global] directives this request
// wants changed, or an error code if any present field fails validation.
// Nothing is applied to smb.conf yet -- that's samba.WriteShareConfig's
// job, gated by testparm, same as every share write.
func (req *globalConfigRequest) directives(current map[string]string) ([]samba.Directive, string) {
	var out []samba.Directive
	text := func(key string, v *string) bool {
		val, ok := cleanGlobalText(v)
		if !ok {
			return false
		}
		out = append(out, samba.Directive{Key: key, Value: val})
		return true
	}
	textMatch := func(key string, v *string, pattern *regexp.Regexp) bool {
		val, ok := cleanGlobalText(v)
		if !ok {
			return false
		}
		if val != "" && !pattern.MatchString(val) {
			return false
		}
		out = append(out, samba.Directive{Key: key, Value: val})
		return true
	}
	enum := func(key, enumKey string, v *string) bool {
		val := strings.TrimSpace(*v)
		if !globalEnumAllowed[enumKey][val] {
			return false
		}
		out = append(out, samba.Directive{Key: key, Value: val})
		return true
	}

	if req.Workgroup != nil && !textMatch("workgroup", req.Workgroup, netbiosPattern) {
		return nil, "validation_error"
	}
	if req.NetbiosName != nil && !textMatch("netbios name", req.NetbiosName, netbiosPattern) {
		return nil, "validation_error"
	}
	if req.ServerString != nil && !text("server string", req.ServerString) {
		return nil, "text_invalid"
	}
	if req.Netbios != nil {
		val := "yes"
		if *req.Netbios {
			val = "" // on is Samba's own default
		}
		out = append(out, samba.Directive{Key: "disable netbios", Value: val})
	}
	if req.Interfaces != nil && !textMatch("interfaces", req.Interfaces, hostsListPattern) {
		return nil, "validation_error"
	}
	if req.HostsAllow != nil && !textMatch("hosts allow", req.HostsAllow, hostsListPattern) {
		return nil, "validation_error"
	}
	if req.MinProtocol != nil && !enum("min protocol", "min_protocol", req.MinProtocol) {
		return nil, "validation_error"
	}
	if req.ServerSigning != nil && !enum("server signing", "server_signing", req.ServerSigning) {
		return nil, "validation_error"
	}
	if req.SmbEncrypt != nil && !enum("smb encrypt", "smb_encrypt", req.SmbEncrypt) {
		return nil, "validation_error"
	}
	if req.LogLevel != nil && !enum("log level", "log_level", req.LogLevel) {
		return nil, "validation_error"
	}
	if req.MaxLogSize != nil {
		val := strings.TrimSpace(*req.MaxLogSize)
		if val != "" {
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return nil, "validation_error"
			}
		}
		out = append(out, samba.Directive{Key: "max log size", Value: val})
	}
	if req.RestrictAnonymous != nil {
		val := ""
		if *req.RestrictAnonymous {
			val = "2"
		}
		out = append(out, samba.Directive{Key: "restrict anonymous", Value: val})
	}
	if req.BindInterfacesOnly != nil {
		val := ""
		if *req.BindInterfacesOnly {
			val = "yes"
		}
		out = append(out, samba.Directive{Key: "bind interfaces only", Value: val})
	}
	if req.FullAudit != nil {
		out = append(out, samba.SetFileAuditAll(current, *req.FullAudit)...)
	}
	return out, ""
}

// globalEnumSame lists other spellings Samba takes for a value the UI
// offers. SMB2 and SMB3 stand for the newest dialect of each.
var globalEnumSame = map[string]map[string]string{
	"min_protocol":   {"SMB2_10": "SMB2", "SMB3": "SMB3_11"},
	"server_signing": {"REQUIRED": "mandatory", "FORCE": "mandatory", "FORCED": "mandatory", "ENFORCED": "mandatory"},
	"smb_encrypt": {"MANDATORY": "required", "FORCE": "required", "FORCED": "required", "ENFORCED": "required",
		"DISABLED": "off", "NO": "off", "FALSE": "off", "0": "off"},
}

// globalEnumValue turns a hand-written value into the UI's own word for it.
// One the UI has no word for is returned as it is, and shown as it is.
func globalEnumValue(key, v string) string {
	for known := range globalEnumAllowed[key] {
		if strings.EqualFold(known, v) {
			return known
		}
	}
	if same, ok := globalEnumSame[key][strings.ToUpper(v)]; ok {
		return same
	}
	return v
}

// interfacesJSON lists the server's interfaces for the "interfaces" picker,
// each with the entries of the current value that select it.
func interfacesJSON(current string) []map[string]any {
	out := []map[string]any{}
	ifs, err := samba.ListInterfaces()
	if err != nil {
		return out
	}
	entries := samba.SplitHostList(current)
	for _, n := range ifs {
		addrs, by := []string{}, []string{}
		for _, a := range n.Addrs {
			addrs = append(addrs, a.String())
		}
		for _, e := range entries {
			if slices.Contains(samba.SelectedBy(e, ifs), n.Name) {
				by = append(by, e)
			}
		}
		out = append(out, map[string]any{"name": n.Name, "kind": n.Kind(), "network": n.Network(), "addresses": addrs, "matched_by": by})
	}
	return out
}

// checkNetwork refuses network settings that would quietly do nothing or
// leave smbd listening nowhere: smbd takes an interface that doesn't exist
// without a word and, bound to the listed ones only, then accepts no
// connection at all after its next start.
func (req *globalConfigRequest) checkNetwork(current map[string]string, ifs []samba.NetInterface) (code string, vars map[string]string) {
	if req.HostsAllow != nil {
		// EXCEPT takes something away from what precedes it.
		if l := samba.SplitHostList(*req.HostsAllow); len(l) > 0 && (strings.EqualFold(l[0], "EXCEPT") || strings.EqualFold(l[len(l)-1], "EXCEPT")) {
			return "hosts_except_invalid", nil
		}
		for _, e := range samba.SplitHostList(*req.HostsAllow) {
			if !samba.ValidHostEntry(e) {
				return "hosts_entry_invalid", map[string]string{"value": e}
			}
		}
	}
	if req.Interfaces == nil && (req.BindInterfacesOnly == nil || !*req.BindInterfacesOnly) {
		return "", nil
	}
	matches := func(e string) bool {
		return len(samba.SelectedBy(e, ifs)) > 0
	}
	old := samba.SplitHostList(current["interfaces"])
	entries, bind := old, samba.DirectiveBool(current["bind interfaces only"], false)
	if req.BindInterfacesOnly != nil {
		bind = *req.BindInterfacesOnly
	}
	if req.Interfaces != nil {
		entries = samba.SplitHostList(*req.Interfaces)
		for _, e := range entries {
			// One already there may just be down at the moment (a VPN).
			if !matches(e) && !slices.Contains(old, e) {
				// An address: most likely a device that should be let in,
				// which is what "hosts allow" is for.
				if e[0] >= '0' && e[0] <= '9' || strings.Contains(e, ":") {
					return "interface_not_own", map[string]string{"value": e}
				}
				return "interface_unknown", map[string]string{"value": e}
			}
		}
	}
	if bind && len(entries) > 0 && !slices.ContainsFunc(entries, matches) {
		return "interfaces_unreachable", map[string]string{"value": strings.Join(entries, " ")}
	}
	return "", nil
}

// sameNames reports a request that would make workgroup and NetBIOS name
// equal: nmbd then registers only one of the two.
func sameNames(req globalConfigRequest, current map[string]string) bool {
	if req.Workgroup == nil && req.NetbiosName == nil {
		return false
	}
	group, name := current["workgroup"], current["netbios name"]
	if req.Workgroup != nil {
		group = strings.TrimSpace(*req.Workgroup)
	}
	if req.NetbiosName != nil {
		name = strings.TrimSpace(*req.NetbiosName)
	}
	return name != "" && strings.EqualFold(group, name)
}

// globalConfigJSON reads back [global]'s current directives in the same
// shape globalConfigRequest accepts them, so GET and a successful PUT's
// response are always built by the same code -- an empty string means
// "not set, Samba's own default applies," never a fabricated Sambly
// default.
func globalConfigJSON(content string) map[string]any {
	d := samba.GlobalDirectives(content)
	return map[string]any{
		"workgroup":            d["workgroup"],
		"netbios_name":         d["netbios name"],
		"server_string":        d["server string"],
		"netbios":              samba.NetBIOSOn(content),
		"min_protocol":         globalEnumValue("min_protocol", d["min protocol"]),
		"server_signing":       globalEnumValue("server_signing", d["server signing"]),
		"smb_encrypt":          globalEnumValue("smb_encrypt", d["smb encrypt"]),
		"restrict_anonymous":   d["restrict anonymous"] == "2",
		"interfaces":           d["interfaces"],
		"hosts_allow":          d["hosts allow"],
		"bind_interfaces_only": samba.DirectiveBool(d["bind interfaces only"], false),
		"log_level":            d["log level"],
		"max_log_size":         d["max log size"],
		"full_audit":           samba.FileAuditAll(content),
		"available_interfaces": interfacesJSON(d["interfaces"]),
	}
}

func (s *Server) handleGetGlobalConfig(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	content, err := samba.ReadShareConfig(s.shareConfigPath(r))
	if err != nil {
		s.logger.ErrorContext(ctx, "reading smb.conf", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	writeJSON(w, http.StatusOK, globalConfigJSON(content))
}

func (s *Server) handleUpdateGlobalConfig(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req globalConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	s.shareConfMu.Lock()
	defer s.shareConfMu.Unlock()

	configPath := s.shareConfigPath(r)
	content, err := samba.ReadShareConfig(configPath)
	if err != nil {
		s.logger.ErrorContext(ctx, "reading smb.conf", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	current := samba.GlobalDirectives(content)
	directives, errCode := req.directives(current)
	errVars := map[string]string{"field": "server string"}
	if errCode == "" && len(directives) == 0 {
		errCode = "validation_error"
	}
	if errCode == "" && (req.Interfaces != nil || req.BindInterfacesOnly != nil || req.HostsAllow != nil) {
		ifs, err := samba.ListInterfaces()
		if err != nil {
			s.logger.ErrorContext(ctx, "listing network interfaces", "error", err)
			s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
			return
		}
		errCode, errVars = req.checkNetwork(current, ifs)
	}
	if errCode == "" && sameNames(req, current) {
		errCode = "names_equal"
	}
	if errCode != "" {
		s.apiError(w, r, http.StatusBadRequest, errCode, errVars)
		return
	}
	newContent := samba.ApplySetGlobalDirectives(content, directives)
	if req.FullAudit != nil { // only then do the shares follow
		newContent = samba.SyncFileAudit(content, newContent)
	}

	if !s.onlyThisShare(w, r, configPath, samba.ApplySetGlobalDirectives(content, directives), "global_config.updated", samba.ShareChange{Name: "global", Set: directives}) {
		return
	}

	keys := make([]string, len(directives))
	for i, d := range directives {
		keys[i] = d.Key
	}
	target := strings.Join(keys, ", ")

	result, err := samba.WriteShareConfig(ctx, configPath, newContent)
	if err != nil {
		s.logger.ErrorContext(ctx, "writing smb.conf global settings", "error", err)
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "global_config.updated", Target: target,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	if !result.OK {
		detail := strings.Join(result.Errors, "; ")
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "global_config.updated", Target: target,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})
		s.apiError(w, r, http.StatusUnprocessableEntity, "config_invalid", map[string]string{"detail": detail})
		return
	}

	s.noteConfChange(ctx, content, newContent)
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "global_config.updated", Target: target,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: reloadDetail(result)})
	body := globalConfigJSON(newContent)
	// smbd loads a share's modules when a client opens it.
	body["reopen"] = req.FullAudit != nil && len(s.openShares(ctx, newContent, "")) > 0
	writeJSON(w, http.StatusOK, s.withReloadWarning(r, result, body))
}
