package addons

import (
	"strings"
	"testing"
)

func manifestWith(t *testing.T, perms string) Manifest {
	t.Helper()
	m, err := ParseManifest([]byte(strings.Replace(goodManifest, "permissions: {privileged: false}", "permissions: "+perms, 1)))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func svc(body string) []byte { return []byte("services:\n  app:\n    image: x/y:1\n" + body) }

func TestCheckComposeRefusesWhatTheManifestDoesNotDeclare(t *testing.T) {
	plain := manifestWith(t, "{privileged: false}")
	for name, body := range map[string]string{
		"privileged":        "    privileged: true\n",
		"host network":      "    network_mode: host\n",
		"docker.sock short": "    volumes:\n      - /var/run/docker.sock:/var/run/docker.sock\n",
		"docker.sock long":  "    volumes:\n      - {type: bind, source: /run/docker.sock, target: /d.sock}\n",
		"device":            "    devices:\n      - /dev/dri:/dev/dri\n",
		"SYS_ADMIN":         "    cap_add: [SYS_ADMIN]\n",
		"cap ALL":           "    cap_add:\n      - ALL\n",
		"unconfined":        "    security_opt:\n      - seccomp:unconfined\n",
		"no-new-priv off":   "    security_opt: [\"no-new-privileges:false\"]\n",
		"host pid":          "    pid: host\n",
		"host ipc":          "    ipc: host\n",
		"mount /":           "    volumes:\n      - /:/host\n",
		"mount /etc":        "    volumes:\n      - /etc/../etc/shadow:/s:ro\n",
		"mount /proc":       "    volumes:\n      - /proc:/proc\n",
		"extends":           "    extends:\n      file: other.yml\n      service: a\n",
	} {
		if err := CheckCompose(plain, svc(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := CheckCompose(plain, []byte("include:\n  - other.yml\nservices:\n  a: {image: x}\n")); err == nil {
		t.Error("include accepted")
	}
}

func TestCheckComposeAcceptsDeclaredAndHarmlessThings(t *testing.T) {
	declared := manifestWith(t, "{privileged: true, dockerSocket: true, hostNetwork: true, devices: [/dev/dri]}")
	for name, body := range map[string]string{
		"privileged":  "    privileged: true\n",
		"host net":    "    network_mode: host\n",
		"docker.sock": "    volumes:\n      - /var/run/docker.sock:/var/run/docker.sock\n",
		"device":      "    devices: [\"/dev/dri:/dev/dri\"]\n",
		"SYS_ADMIN":   "    cap_add: [SYS_ADMIN]\n",
	} {
		if err := CheckCompose(declared, svc(body)); err != nil {
			t.Errorf("%s declared but refused: %v", name, err)
		}
	}
	plain := manifestWith(t, "{privileged: false}")
	harmless := "    cap_add: [NET_BIND_SERVICE, CAP_CHOWN]\n    network_mode: bridge\n    privileged: false\n" +
		"    volumes:\n      - config:/config\n      - ./data:/data\n      - /mnt/tank/media:/media:ro\n      - ${DATA_DIR}:/x\n      - /srv/etcetera:/e\n" +
		"    security_opt: [\"no-new-privileges:true\"]\nvolumes:\n  config: {}\n"
	if err := CheckCompose(plain, svc(harmless)); err != nil {
		t.Fatalf("ordinary compose refused: %v", err)
	}
	if err := CheckCompose(plain, []byte(composeYAML)); err != nil {
		t.Fatalf("fixture compose refused: %v", err)
	}
}
