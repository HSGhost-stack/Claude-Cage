package cmdclass

import "strings"

type fileAccess int

const (
	accessRead fileAccess = iota
	accessWrite
	accessDelete
)

// providerDrives are PowerShell drives that are not folders, and what
// reaching them needs.
var providerDrives = map[string][2]Capability{
	"env":      {HostInfo, SystemChange},
	"hklm":     {HostInfo, SystemChange},
	"hkcu":     {HostInfo, SystemChange},
	"registry": {HostInfo, SystemChange},
	"cert":     {HostInfo, SystemChange},
	"wsman":    {HostInfo, SystemChange},
}

// filePart adds what reaching path w needs.
func (c *classifier) filePart(display string, w word, access fileAccess) {
	if !w.known {
		if w.prefix != "" {
			if p, ok := c.env.resolve(c.cwd, w.prefix); ok && c.env.inside(p) && !strings.Contains(w.text, "..") {
				if access == accessRead {
					c.result.add(display, ReadProject, "")
					return
				}
			}
		}
		switch access {
		case accessRead:
			c.result.add(display, OutsideFiles, "路径是算出来的，无法确认在项目里")
		case accessWrite:
			c.result.add(display, OutsideFiles, "写入的路径是算出来的，无法确认在项目里")
		default:
			c.result.add(display, DeleteFiles, "")
			c.result.add(display, OutsideFiles, "删除的路径是算出来的，无法确认在项目里")
		}
		return
	}
	for _, value := range w.values {
		c.filePath(display, value, access)
	}
}

func (c *classifier) filePath(display, value string, access fileAccess) {
	if c.env.Windows && strings.EqualFold(value, "nul") || !c.env.Windows && value == "/dev/null" || value == "" {
		return
	}
	if c.env.isUNC(value) {
		c.result.add(display, Egress, "访问其他计算机上的文件")
		return
	}
	if c.shell == shellPowerShell {
		if drive, _, found := strings.Cut(value, ":"); found && len(drive) > 1 && !strings.ContainsAny(drive, `\/`) {
			drive = toLower(drive)
			if caps, ok := providerDrives[drive]; ok {
				if access == accessRead {
					c.result.add(display, caps[0], "读取 "+drive+": 驱动器")
				} else {
					c.result.add(display, caps[1], "修改 "+drive+": 驱动器")
				}
				return
			}
			c.result.add(display, Unrecognized, "不支持 "+drive+": 驱动器")
			return
		}
	}
	p, ok := c.env.resolve(c.cwd, value)
	inside := ok && c.env.inside(p)
	switch access {
	case accessRead:
		if inside {
			c.result.add(display, ReadProject, "")
			return
		}
	case accessWrite:
		if inside {
			c.result.add(display, WriteProject, "")
			return
		}
	case accessDelete:
		c.result.add(display, DeleteFiles, "")
		if inside {
			return
		}
	}
	if !ok {
		c.result.add(display, OutsideFiles, "无法确认路径 "+value+" 在项目里")
		return
	}
	c.result.add(display, OutsideFiles, "项目外的路径 "+value)
}
