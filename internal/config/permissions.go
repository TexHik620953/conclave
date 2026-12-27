package config

import (
	"fmt"
	"strconv"

	"gopkg.in/yaml.v3"
)

// PermissionSetting only contains policy fields suitable for Settings.
type PermissionSetting struct {
	Name      string `json:"name"`
	Value     string `json:"value"`
	Source    string `json:"source"`
	Requested string `json:"requested,omitempty"`
}

func (p Permissions) settings() []PermissionSetting {
	return []PermissionSetting{
		{Name: "shell", Value: p.Shell},
		{Name: "write", Value: p.Write},
		{Name: "outside_cwd", Value: p.OutsideCwd},
		{Name: "network", Value: p.Network},
		{Name: "allow_private_network", Value: strconv.FormatBool(p.AllowPrivateNetwork)},
		{Name: "yolo", Value: strconv.FormatBool(p.Yolo)},
	}
}

// Record explicit values, including false and overrides equal to the parent.
// Never expose arbitrary keys or the original YAML to the Web client.
func (c *Config) decodeLayer(b []byte, workspace bool) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 {
		return nil
	}
	var fields struct {
		Permissions map[string]any `yaml:"permissions"`
		Search      SearchConfig   `yaml:"search"`
	}
	if err := doc.Decode(&fields); err != nil {
		return err
	}
	parent, search := c.Permissions, c.Search
	providers := c.Providers
	if workspace {
		// YAML merges into existing maps in place. Detach the global map
		// before decoding this layer so a project cannot change connections.
		c.Providers = nil
	}
	if err := doc.Decode(c); err != nil {
		return err
	}
	if workspace {
		// Provider connections are global-only.
		c.Providers = providers
	}
	requested := c.Permissions.settings()
	for _, field := range requested {
		switch field.Name {
		case "yolo", "allow_private_network":
			continue
		}
		switch field.Value {
		case "allow", "deny", "ask":
		default:
			return fmt.Errorf("permissions.%s: expected allow, deny or ask", field.Name)
		}
	}
	source := "global"
	if workspace {
		source = "workspace"
		c.Permissions.restrictTo(parent)
		if c.Search.Provider != search.Provider || c.Search.BaseURL != search.BaseURL {
			c.Search.APIKey = fields.Search.APIKey
		}
	}
	if c.permissionSettings == nil {
		c.permissionSettings = defaultSettings(parent)
	}
	for i, field := range c.Permissions.settings() {
		if fields.Permissions[field.Name] == nil {
			continue
		}
		if field.Value != requested[i].Value {
			c.permissionSettings[i].Requested = requested[i].Value
			continue
		}
		field.Source = source
		c.permissionSettings[i] = field
	}
	return nil
}

func (c *Config) PermissionSettings() []PermissionSetting {
	if c.permissionSettings != nil {
		return append([]PermissionSetting(nil), c.permissionSettings...)
	}
	return defaultSettings(c.Permissions)
}

func defaultSettings(p Permissions) []PermissionSetting {
	settings := p.settings()
	for i := range settings {
		settings[i].Source = "default"
	}
	return settings
}
