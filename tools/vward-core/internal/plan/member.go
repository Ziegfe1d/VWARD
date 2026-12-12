package plan

import (
	"fmt"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

// AddServiceMember grants a single include and its inverse. Creating a group
// is permitted only for an absent name. No route or ownership claim is issued.
func AddServiceMember(cur *ndm.Model, group, host string, marker string) (*Plan, error) {
	if !validName(group) || host == "" || strings.ContainsAny(host, " \t\r\n") ||
		(marker != "") != (cur.Groups[group] == nil) || (marker != "" && !validName(marker)) {
		return nil, fmt.Errorf("plan: invalid service member or group state")
	}
	area := "group:" + group
	groupCmd := "object-group fqdn " + group
	member := groupCmd + " include " + host
	p := &Plan{}
	if marker != "" {
		p.Steps = append(p.Steps,
			Step{Area: area, Cmd: groupCmd, Undo: "no " + groupCmd},
			Step{Area: area, Cmd: groupCmd + " description " + quote(marker), Undo: "no " + groupCmd + " description"})
	}
	p.Steps = append(p.Steps, Step{Area: area, Cmd: member, Undo: "no " + member})
	return p, nil
}
