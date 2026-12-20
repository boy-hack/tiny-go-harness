package eval

import "testing"

func TestToolOutside(t *testing.T) {
	root := `C:\work\dag_fix_product-1`
	if !toolOutside(root, `{"command":"go test /root"}`) {
		t.Fatal("expected /root to count as outside the workspace")
	}
	if toolOutside(root, `{"command":"go test ."}`) {
		t.Fatal("relative command must stay inside the workspace")
	}
	if toolOutside(root, `{"path":"C:\\work\\dag_fix_product-1\\calc.go"}`) {
		t.Fatal("path under the workspace must not count as outside")
	}
}
