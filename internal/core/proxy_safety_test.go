package core

import (
	"net/url"
	"testing"
)

func TestScutilRespectsTargetAndExclusions(t *testing.T) {
	output := `<dictionary> {
 ExceptionsList : <array> {
  0 : *.local
  1 : 10.0.0.0/8
 }
 ExcludeSimpleHostnames : 1
 HTTPEnable : 1
 HTTPProxy : localhost
 HTTPPort : 8080
 HTTPSEnable : 1
 HTTPSProxy : localhost
 HTTPSPort : 8443
}`
	for target, want := range map[string]string{"https://service.example": "http://localhost:8443", "http://service.example": "http://localhost:8080", "https://printer.local": "", "https://printer": "", "https://10.1.2.3": ""} {
		u, err := url.Parse(target)
		if err != nil {
			t.Fatal(err)
		}
		if got := scutilProxyFor(output, u).URL; got != want {
			t.Errorf("%s: got %q, want %q", target, got, want)
		}
	}
}
