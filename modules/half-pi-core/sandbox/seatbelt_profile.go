package sandbox

import (
	"fmt"
	"strings"
)

func (s *Sandbox) buildSeatbeltProfile(extraReadOnly ...string) (string, error) {
	var buf strings.Builder
	buf.WriteString("(version 1)\n")
	buf.WriteString("(allow default)\n")
	buf.WriteString("(deny file-write*)\n")
	buf.WriteString("(allow file-write* (literal \"/dev/null\") (literal \"/dev/tty\") (regex #\"^/dev/ttys[0-9]+$\"))\n")

	if s.info.Mode == ModeWorkspaceWrite {
		buf.WriteString("(allow file-write* (subpath \"/tmp\") (subpath \"/private/tmp\") (subpath \"/var/folders\") (subpath \"/private/var/folders\"))\n")
		if s.cfg.WorkDir != "" {
			if err := writeSeatbeltSubpaths(&buf, "allow file-write*", s.cfg.WorkDir); err != nil {
				return "", err
			}
		}
	}

	if !s.cfg.AllowNetwork {
		buf.WriteString("(deny network*)\n")
	}

	for _, readOnly := range s.cfg.ExtraReadOnly {
		if err := writeSeatbeltSubpaths(&buf, "deny file-write*", readOnly); err != nil {
			return "", err
		}
	}
	for _, readOnly := range extraReadOnly {
		readOnly = strings.TrimSpace(readOnly)
		if readOnly == "" {
			continue
		}
		if err := writeSeatbeltSubpaths(&buf, "deny file-write*", readOnly); err != nil {
			return "", err
		}
	}
	for _, masked := range s.cfg.MaskedPaths {
		if err := writeSeatbeltSubpaths(&buf, "deny file-read* file-write*", masked); err != nil {
			return "", err
		}
	}
	return buf.String(), nil
}

func writeSeatbeltSubpaths(buf *strings.Builder, action, path string) error {
	resolved, err := canonicalSandboxPath(path)
	if err != nil {
		return fmt.Errorf("resolve Seatbelt path %q: %w", path, err)
	}
	writeSubpathRule(buf, action, path)
	if resolved != path {
		writeSubpathRule(buf, action, resolved)
	}
	return nil
}

func writeSubpathRule(buf *strings.Builder, action, path string) {
	buf.WriteString("(")
	buf.WriteString(action)
	buf.WriteString(" (subpath \"")
	buf.WriteString(escapeSBPL(path))
	buf.WriteString("\"))\n")
}

func escapeSBPL(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}
