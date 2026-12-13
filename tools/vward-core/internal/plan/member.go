package plan

import (
	"fmt"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

// AddServiceMembers grants exact includes and their inverse. Creating a group
// is permitted only for an absent name. No route or ownership claim is issued.
func AddServiceMembers(cur *ndm.Model, group string, hosts []string, marker string) (*Plan, error) {
	if !validName(group) || len(hosts) == 0 ||
		(marker != "") != (cur.Groups[group] == nil) || (marker != "" && !validName(marker)) {
		return nil, fmt.Errorf("plan: invalid service member or group state")
	}
	area := "group:" + group
	groupCmd := "object-group fqdn " + group
	p := &Plan{}
	if marker != "" {
		p.Steps = append(p.Steps,
			Step{Area: area, Cmd: groupCmd, Undo: "no " + groupCmd},
			Step{Area: area, Cmd: groupCmd + " description " + quote(marker), Undo: "no " + groupCmd + " description"})
	}
	for _, host := range hosts {
		if host == "" || strings.ContainsAny(host, " \t\r\n") {
			return nil, fmt.Errorf("plan: invalid service member")
		}
		member := groupCmd + " include " + host
		p.Steps = append(p.Steps, Step{Area: area, Cmd: member, Undo: "no " + member})
	}
	return p, nil
}
