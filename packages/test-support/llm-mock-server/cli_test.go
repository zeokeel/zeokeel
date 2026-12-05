// Port of DSH packages/test-support/llm-mock-server/tests/cli.spec.ts.

package llmmockserver_test

import (
	"strings"
	"testing"

	llmmockserver "github.com/zeokeel/zeokeel/packages/test-support/llm-mock-server"
)

func TestCLIReturnsHelpWithoutRequiringASequence(t *testing.T) {
	result, err := llmmockserver.ParseCLIArgs([]string{"--help"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Kind != llmmockserver.CLIKindHelp {
		t.Fatalf("kind = %q", result.Kind)
	}
	if !strings.Contains(llmmockserver.MockLlmCLIUsage, "--sequence") {
		t.Fatal("usage misses --sequence")
	}
}

func TestCLIParsesEveryRequestAndListenerOption(t *testing.T) {
	result, err := llmmockserver.ParseCLIArgs([]string{
		"--sequence", "connection_refused,partial_disconnect,success",
		"--host", "localhost",
		"--port", "9010",
		"--api-key", "mock-key",
		"--listen-delay-ms", "100",
		"--repeat-last",
		"--success-text", "done",
		"--partial-text", "half",
		"--reasoning-text", "think",
		"--chunk-size", "2",
		"--chunk-delay-ms", "3",
		"--disconnect-delay-ms", "4",
		"--retry-after-ms", "5000",
		"--request-id", "request-1",
		"--tool-name", "lookup",
		"--tool-arguments", `{"id":1}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Kind != llmmockserver.CLIKindRun {
		t.Fatalf("kind = %q", result.Kind)
	}
	config := result.Config
	if !config.StartsUnavailable || config.ListenDelayMs != 100 {
		t.Fatalf("config = %+v", config)
	}
	server := config.Server
	if strings.Join(server.Sequence, ",") != "partial_disconnect,success" {
		t.Fatalf("sequence = %v", server.Sequence)
	}
	if server.Host != "localhost" || server.Port != 9010 || server.APIKey != "mock-key" || !server.RepeatLast {
		t.Fatalf("server = %+v", server)
	}
	if server.SuccessText != "done" || server.PartialText != "half" || server.ReasoningText != "think" {
		t.Fatalf("texts = %+v", server)
	}
	if server.ChunkSize != 2 || server.ChunkDelayMs != 3 || server.DisconnectDelayMs != 4 || server.RetryAfterMs != 5000 {
		t.Fatalf("timing = %+v", server)
	}
	if server.RequestID != "request-1" || server.ToolName != "lookup" || server.ToolArguments != `{"id":1}` {
		t.Fatalf("request shape = %+v", server)
	}
}

func TestCLIUsesStandaloneDefaultsForAnOrdinarySequence(t *testing.T) {
	result, err := llmmockserver.ParseCLIArgs([]string{"--sequence", "success"})
	if err != nil {
		t.Fatal(err)
	}
	config := result.Config
	if config.StartsUnavailable || config.ListenDelayMs != 0 {
		t.Fatalf("config = %+v", config)
	}
	if strings.Join(config.Server.Sequence, ",") != "success" || config.Server.Port != 8000 || config.Server.RepeatLast {
		t.Fatalf("server = %+v", config.Server)
	}
}

func TestCLIUsesTheDefaultUnavailableInterval(t *testing.T) {
	result, err := llmmockserver.ParseCLIArgs([]string{"--sequence", "connection_refused,success", "--port", "8001"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Config.StartsUnavailable || result.Config.ListenDelayMs != 750 {
		t.Fatalf("config = %+v", result.Config)
	}
}

func TestCLIParsesAReproducibleWeightedRandomProfile(t *testing.T) {
	result, err := llmmockserver.ParseCLIArgs([]string{
		"--sequence", "random", "--repeat-last", "--seed", "42",
		"--random-weights", "success=8,partial_disconnect=2",
	})
	if err != nil {
		t.Fatal(err)
	}
	server := result.Config.Server
	if server.RandomSeed == nil || *server.RandomSeed != 42 {
		t.Fatalf("seed = %v", server.RandomSeed)
	}
	want := llmmockserver.RandomWeights{{Behavior: "success", Weight: 8}, {Behavior: "partial_disconnect", Weight: 2}}
	if len(server.RandomWeights) != len(want) {
		t.Fatalf("weights = %+v", server.RandomWeights)
	}
	for index, entry := range want {
		if server.RandomWeights[index] != entry {
			t.Fatalf("weights = %+v", server.RandomWeights)
		}
	}
	if server.Port != 8000 || !server.RepeatLast {
		t.Fatalf("server = %+v", server)
	}
}

func TestCLIRejectsInvalidArgv(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want string
	}{
		{"missing sequence", nil, "--sequence is required"},
		{"unknown option", []string{"--wat"}, "Unknown option '--wat'"},
		{"unknown option with value", []string{"--wat", "x"}, "Unknown option '--wat'"},
		{"missing value", []string{"--port"}, "Option '--port <value>' argument missing"},
		{"positional", []string{"--sequence", "success", "stray"}, "Unexpected argument 'stray'"},
		{"non finite port", []string{"--port", "NaN", "--sequence", "success"}, "finite number"},
		{"trailing comma", []string{"--sequence", "success,"}, "non-empty"},
		{"refusal not first", []string{"--sequence", "success,connection_refused"}, "only as the first"},
		{"refusal alone", []string{"--sequence", "connection_refused"}, "must be followed"},
		{"unknown behavior", []string{"--sequence", "unknown"}, "unknown behavior"},
		{"refusal zero port", []string{"--sequence", "connection_refused,success", "--port", "0"}, "nonzero"},
		{"delay without refusal", []string{"--sequence", "success", "--listen-delay-ms", "5"}, "requires connection_refused"},
		{"negative delay", []string{"--sequence", "connection_refused,success", "--listen-delay-ms=-1"}, "integer between 0 and 2147483647"},
		{"fractional delay", []string{"--sequence", "connection_refused,success", "--listen-delay-ms", "1.5"}, "integer between 0 and 2147483647"},
		{"oversized delay", []string{"--sequence", "connection_refused,success", "--listen-delay-ms", "2147483648"}, "integer between 0 and 2147483647"},
		{"seed without random", []string{"--sequence", "success", "--seed", "1"}, "require random"},
		{"weight without value", []string{"--sequence", "random", "--random-weights", "success"}, "expects behavior=weight"},
		{"random weight", []string{"--sequence", "random", "--random-weights", "random=1"}, "concrete behavior"},
		{"duplicate weight", []string{"--sequence", "random", "--random-weights", "success=1,success=2"}, "duplicate"},
		{"non finite weight", []string{"--sequence", "random", "--random-weights", "success=nope"}, "finite number"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := llmmockserver.ParseCLIArgs(testCase.argv)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want %q", err, testCase.want)
			}
		})
	}
}

func TestCLIHelpWinsOverInvalidArguments(t *testing.T) {
	result, err := llmmockserver.ParseCLIArgs([]string{"--wat", "--help"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Kind != llmmockserver.CLIKindHelp {
		t.Fatalf("kind = %q", result.Kind)
	}
}
