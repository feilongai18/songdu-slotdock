package main

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
)

// Expand a template argument once, with no shell evaluation, file lookup or
// references to sensitive parameters. Values remain a single argv element.
var placeholder = regexp.MustCompile("\\$\\{([A-Z][A-Z0-9_]*)\\}")

func expandArgument(t Item, arg string, values map[string]string) (string, error) {
	if strings.ContainsAny(arg, "\x00\r\n") {
		return "", errors.New("启动参数不能含换行符")
	}
	var fault error
	out := placeholder.ReplaceAllStringFunc(arg, func(field string) string {
		k := field[2 : len(field)-1]
		for _, p := range t.Params {
			if p.Name == k && p.Type != "secret" {
				if value, ok := values[k]; ok {
					return value
				}
				return p.Default
			}
		}
		fault = errors.New("不允许引用未声明字段或在命令中使用密钥")
		return ""
	})
	if strings.Contains(out, "$"+"{") || strings.ContainsAny(out, "\x00\r\n") {
		return "", errors.New("嵌套引用或参数无效")
	}
	return out, fault
}
func checkContainerIsolation(ctx context.Context, id string) error {
	app := "sd-" + id
	network := app + "-net"
	if !owned(ctx, app, id) {
		return errors.New("实例隔离标识不符")
	}
	if inspect(ctx, app, "{{len .NetworkSettings.Networks}} {{.HostConfig.Privileged}} {{.HostConfig.NetworkMode}}") != "1 false "+network {
		// A stopped workload can temporarily have no active network.
		if inspect(ctx, app, "{{.State.Running}}") == "false" {
			return errors.New("实例未运行")
		}
		return errors.New("实例网络隔离条件不符")
	}
	netInfo, e := run(ctx, "network", "inspect", "--format", "{{.Internal}} {{.EnableIPv6}} {{index .Labels \"slotdock.instance\"}}", network)
	if e != nil || netInfo != "true false "+id {
		return errors.New("网络隔离策略或 IPv6 状态异常")
	}
	return nil
}
func (s *Center) isolateRuntime(i Item) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if e := s.mustStop(ctx, Job{Instance: i}); e != nil {
		s.log("audit", "隔离后未能确认停机", "error", i.Name, i)
	}
}
