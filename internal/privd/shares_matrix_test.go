package privd

import (
	"fmt"
	"testing"

	"github.com/serpis172/Yubeos/internal/shares"
)

// The allowlist is coupled to the renderer: a parameter RenderSamba starts emitting, or an option RenderExports
// starts adding, must not make the helper refuse a configuration the UI just previewed. The fixture below walks
// every combination of the share flags, so a new branch in the renderer is exercised, not only the rich example.
func TestHelperAcceptsEveryRendering(t *testing.T) {
	var list []shares.Share
	n := 0
	for _, proto := range []string{"smb", "nfs"} {
		for _, readOnly := range []bool{false, true} {
			for _, guest := range []bool{false, true} {
				for _, browseable := range []bool{false, true} {
					for _, timeMachine := range []bool{false, true} {
						for _, recycle := range []bool{false, true} {
							for _, users := range [][]string{nil, {"alice", "bob"}, {"@staff"}} {
								for _, hosts := range [][]string{nil, {"10.0.0.0/8", "fe80::1", "192.168.1.0/24"}} {
									n++
									s := shares.Share{
										ID: fmt.Sprint(n), Name: fmt.Sprintf("s%d", n), Protocol: proto, Path: "/mnt/tank/My Media",
										Comment: "family; # stuff", ReadOnly: readOnly, GuestOK: guest, Browseable: browseable,
										TimeMachine: timeMachine, RecycleBin: recycle, ValidUsers: users, ValidGroups: []string{"staff"},
										HostsAllow: hosts, Enabled: true,
									}
									if proto == "nfs" { // the SMB-only flags are not rendered for NFS
										s.GuestOK, s.TimeMachine, s.RecycleBin = false, false, false
									}
									list = append(list, s)
								}
							}
						}
					}
				}
			}
		}
	}
	if pe := checkSambaContent(shares.RenderSamba(list)); pe != nil {
		t.Fatalf("samba: %v", pe)
	}
	if pe := checkExportsContent(shares.RenderExports(list)); pe != nil {
		t.Fatalf("exports: %v", pe)
	}
}
