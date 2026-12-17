package expr

import (
	"math"
	"testing"
)

func TestRoundHalfEven(t *testing.T) {
	cases := []struct {
		x    float64
		n    int64
		want float64
	}{
		{2.5, 0, 2}, {3.5, 0, 4}, {-2.5, 0, -2}, {-3.5, 0, -4},
		{2.675, 2, 2.68}, {2.665, 2, 2.66}, {1.005, 2, 1.0}, {1.015, 2, 1.02},
		{0.125, 2, 0.12}, {0.135, 2, 0.14}, {1.2345, 3, 1.234}, {1.23451, 3, 1.235},
		{25, -1, 20}, {35, -1, 40}, {1234.5678, -2, 1200}, {0, 2, 0}, {-0.5, 0, 0},
		{123.456, 1, 123.5}, {1e20, 2, 1e20}, {7, 3, 7},
	}
	for _, c := range cases {
		got, err := roundHalfEven(c.x, c.n)
		if err != nil {
			t.Fatalf("round(%v,%d): %v", c.x, c.n, err)
		}
		if got != c.want {
			t.Errorf("round(%v,%d) = %v，期望 %v", c.x, c.n, got, c.want)
		}
	}
	if _, err := roundHalfEven(math.NaN(), 1); err == nil {
		t.Error("NaN 应报错")
	}
	if _, err := roundHalfEven(math.Inf(1), 1); err == nil {
		t.Error("Inf 应报错")
	}
	if _, err := roundHalfEven(1, 400); err == nil {
		t.Error("n 超出范围应报错")
	}
}
