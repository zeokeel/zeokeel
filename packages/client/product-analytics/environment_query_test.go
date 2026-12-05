// Port of DSH packages/client/product-analytics/tests/environment-query.host.spec.ts.
// The Node metadata-command stand-ins are this test binary re-executed as a
// helper process (ZEOKEEL_PA_HELPER selects its behaviour).

package productanalytics

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	switch os.Getenv("ZEOKEEL_PA_HELPER") {
	case "":
		os.Exit(m.Run())
	case "utf8":
		fmt.Print("CPU 型号")
	case "fail":
		fmt.Fprintln(os.Stderr, "private error")
		fmt.Println("private output")
		os.Exit(1)
	case "hang":
		time.Sleep(time.Minute)
	case "big-stdout":
		fmt.Print(strings.Repeat("界", 10000))
	case "big-stderr":
		fmt.Fprint(os.Stderr, strings.Repeat("x", 10000))
	}
	os.Exit(0)
}

func helper(t *testing.T, mode string) {
	t.Helper()
	t.Setenv("ZEOKEEL_PA_HELPER", mode)
}

func queryOptions() QueryOptions {
	return QueryOptions{TimeoutMillis: 5000, MaxOutputBytes: 16384, Signal: context.Background()}
}

func expectQuery(t *testing.T, got, want QueryResult) {
	t.Helper()
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestQueryCapturesUTF8Output(t *testing.T) {
	helper(t, "utf8")
	expectQuery(t, QueryEnvironment(os.Args[0], nil, queryOptions()), QueryResult{Stdout: "CPU 型号"})
}

func TestQueryOmitsNonzeroCommandOutput(t *testing.T) {
	helper(t, "fail")
	expectQuery(t, QueryEnvironment(os.Args[0], nil, queryOptions()), QueryResult{Missing: ReasonQueryFailed})
}

func TestQuerySettlesAFailedSpawn(t *testing.T) {
	expectQuery(t, QueryEnvironment(os.Args[0]+"-nonexistent", nil, queryOptions()), QueryResult{Missing: ReasonQueryFailed})
}

func TestQueryTerminatesATimedOutQuery(t *testing.T) {
	helper(t, "hang")
	options := queryOptions()
	options.TimeoutMillis = 20
	expectQuery(t, QueryEnvironment(os.Args[0], nil, options), QueryResult{Missing: ReasonTimeout})
}

func TestQueryBoundsMultibyteStdout(t *testing.T) {
	helper(t, "big-stdout")
	options := queryOptions()
	options.MaxOutputBytes = 128
	expectQuery(t, QueryEnvironment(os.Args[0], nil, options), QueryResult{Missing: ReasonOutputLimit})
}

func TestQueryBoundsStderr(t *testing.T) {
	helper(t, "big-stderr")
	options := queryOptions()
	options.MaxOutputBytes = 128
	expectQuery(t, QueryEnvironment(os.Args[0], nil, options), QueryResult{Missing: ReasonOutputLimit})
}

func TestQueryAbortsAnInFlightQuery(t *testing.T) {
	helper(t, "hang")
	lifetime, abort := context.WithCancel(context.Background())
	options := queryOptions()
	options.Signal = lifetime
	time.AfterFunc(50*time.Millisecond, abort)
	start := time.Now()
	expectQuery(t, QueryEnvironment(os.Args[0], nil, options), QueryResult{Missing: ReasonQueryFailed})
	if time.Since(start) > 4*time.Second {
		t.Fatal("abort did not terminate the child")
	}
}
