package addons

import (
	"path"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// CheckCompose makes the permission review honest: the admin approves what the manifest DECLARES, so the compose
// file that will actually run must not ask for more. A service that is privileged, shares the host network, mounts
// docker.sock or a system directory, maps devices or adds powerful capabilities is refused unless the manifest
// declares the matching permission (and, as before, the admin accepted it). Things the manifest cannot declare
// (host pid/ipc namespaces, bind-mounting / or /etc, include/extends of other files) are always refused.
func CheckCompose(m Manifest, compose []byte) error {
	var doc struct {
		Include  any            `yaml:"include"`
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(compose, &doc); err != nil {
		return bad("compose file is not valid YAML: %v", err)
	}
	if doc.Include != nil {
		return bad("compose file uses include: add-ons must be a single self-contained compose file")
	}
	perms := m.Spec.Permissions
	declaredDev := map[string]bool{}
	for _, d := range perms.Devices {
		declaredDev[d] = true
	}
	names := make([]string, 0, len(doc.Services))
	for n := range doc.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		svc, _ := doc.Services[name].(map[string]any)
		if svc == nil {
			continue
		}
		refuse := func(what string, declared bool, perm string) error {
			if declared {
				return nil
			}
			if perm == "" {
				return bad("compose service %q %s, which add-ons cannot do", name, what)
			}
			return bad("compose service %q %s but the manifest does not declare %s", name, what, perm)
		}
		if _, ok := svc["extends"]; ok {
			return bad("compose service %q uses extends, which is not allowed", name)
		}
		if truthy(svc["privileged"]) {
			if err := refuse("is privileged", perms.Privileged, "permissions.privileged"); err != nil {
				return err
			}
		}
		if str(svc["network_mode"]) == "host" {
			if err := refuse("uses the host network", perms.HostNetwork, "permissions.hostNetwork"); err != nil {
				return err
			}
		}
		for _, key := range []string{"pid", "ipc", "userns_mode", "uts", "cgroup"} {
			if str(svc[key]) == "host" {
				return refuse("shares the host "+key+" namespace", false, "")
			}
		}
		for _, c := range list(svc["cap_add"]) {
			if !benignCaps[strings.ToUpper(strings.TrimPrefix(strings.ToUpper(str(c)), "CAP_"))] {
				if err := refuse("adds the capability "+str(c), perms.Privileged, "permissions.privileged"); err != nil {
					return err
				}
			}
		}
		for _, o := range list(svc["security_opt"]) {
			s := strings.ToLower(str(o))
			if strings.Contains(s, "unconfined") || s == "no-new-privileges:false" || s == "no-new-privileges=false" {
				if err := refuse("weakens its confinement ("+str(o)+")", perms.Privileged, "permissions.privileged"); err != nil {
					return err
				}
			}
		}
		for _, d := range list(svc["devices"]) {
			host := str(d)
			if m, ok := d.(map[string]any); ok {
				host = str(m["source"])
			}
			host, _, _ = strings.Cut(host, ":")
			if !declaredDev[host] {
				return bad("compose service %q maps the device %q but the manifest does not declare it in permissions.devices", name, host)
			}
		}
		for _, v := range list(svc["volumes"]) {
			src := volumeSource(v)
			if strings.Contains(src, "docker.sock") {
				if err := refuse("mounts docker.sock", perms.DockerSocket, "permissions.dockerSocket"); err != nil {
					return err
				}
				continue
			}
			if systemPath(src) {
				return refuse("bind-mounts the system path "+src, false, "")
			}
		}
	}
	return nil
}

// Capabilities that do not widen what a container can do to the host in a meaningful way.
var benignCaps = map[string]bool{
	"NET_BIND_SERVICE": true, "CHOWN": true, "FOWNER": true, "SETUID": true, "SETGID": true, "KILL": true,
	"DAC_OVERRIDE": true, "NET_RAW": true, "SETFCAP": true, "SETPCAP": true,
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.EqualFold(x, "true") || x == "1"
	}
	return false
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

// volumeSource returns the host side of a short ("src:dst[:mode]") or long ({type: bind, source: ...}) volume.
func volumeSource(v any) string {
	switch x := v.(type) {
	case string:
		src, _, _ := strings.Cut(strings.TrimSpace(x), ":")
		return src
	case map[string]any:
		if str(x["type"]) == "bind" || x["type"] == nil {
			return str(x["source"])
		}
	}
	return ""
}

var systemRoots = []string{"/etc", "/proc", "/sys", "/boot", "/root", "/run", "/var/run", "/var/lib/docker", "/dev"}

// systemPath reports a bind-mount source that exposes the host itself: / or one of the system directories.
func systemPath(src string) bool {
	if !strings.HasPrefix(src, "/") {
		return false // named volume, relative path or an unresolved ${VAR}
	}
	clean := path.Clean(src)
	if clean == "/" {
		return true
	}
	for _, r := range systemRoots {
		if clean == r || strings.HasPrefix(clean, r+"/") {
			return true
		}
	}
	return false
}
