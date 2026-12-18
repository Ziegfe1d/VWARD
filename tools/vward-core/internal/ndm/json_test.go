package ndm

import "testing"

func TestIncompleteGroupsAreNotAccepted(t *testing.T) {
	for _, raw := range []string{
		`{"domain-list25":{"include":[{"address":"googlevideo.com"},{"status":"unknown"}]}}`,
		`{"AdaptiveAuto":null,"domain-list25":{"include":"googlevideo.com"}}`,
		`[{"name":"domain-list25"},{"name":"domain-list25","include":"googlevideo.com"}]`,
	} {
		m := newModel()
		if err := GroupsFromRCI([]byte(raw), m); err == nil || m.Read["groups"] {
			t.Fatalf("incomplete groups marked as read: %s (%v)", raw, err)
		}
	}
}
