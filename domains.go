package main

import (
	"encoding/binary"
	"strings"
)

func readDNSQuestion(p []byte) string {
	if len(p) < 17 || p[2]&0x80 != 0 || binary.BigEndian.Uint16(p[4:6]) != 1 {
		return ""
	}
	i := 12
	var labels []string
	for i < len(p) {
		n := int(p[i])
		i++
		if n == 0 {
			if i+4 > len(p) {
				return ""
			}
			d := strings.ToLower(strings.Join(labels, "."))
			if validHost(d) {
				return d
			}
			return ""
		}
		if n > 63 || i+n > len(p) {
			return ""
		}
		labels = append(labels, string(p[i:i+n]))
		i += n
		if len(labels) > 127 {
			return ""
		}
	}
	return ""
}
