package plugins

import "github.com/monbooru/moncore/apitoken"

type testConf struct {
	Plugins []PluginConfig
	Tokens  apitoken.List
}

func (c *testConf) PluginBlocks() *[]PluginConfig { return &c.Plugins }

func (c *testConf) APITokens() apitoken.List { return c.Tokens }

func (c *testConf) KeepPluginSteps(string, func(string) bool) {}
