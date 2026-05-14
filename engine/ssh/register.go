package ssh

import (
	"gopkg.in/yaml.v3"

	"github.com/a-digi/coco-deploy/engine"
)

func init() {
	engine.Register("ssh", func(raw *yaml.Node, ctx engine.BuildContext) (engine.Engine, error) {
		cfg, err := parseConfig(raw, ctx.ResolveSecret)
		if err != nil {
			return nil, err
		}
		return New(cfg), nil
	})
}
