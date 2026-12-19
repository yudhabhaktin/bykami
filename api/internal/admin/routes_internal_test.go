package admin

import "net/http"

type patterns []string

func (p *patterns) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	*p = append(*p, pattern)
}
func (p *patterns) Handle(pattern string, _ http.Handler) { *p = append(*p, pattern) }
func (c *Console) RoutePatterns() []string {
	var p patterns
	c.registerRoutes(&p)
	return p
}
