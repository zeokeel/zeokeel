// Go-only: the AWS credential sources Bedrock needs beyond a bearer token and
// a local profile's static keys — the SDK's `defaultProvider` chain
// (@aws-sdk/credential-provider-node): web identity
// (sts:AssumeRoleWithWebIdentity), credential_process (a program that prints
// the credential JSON), assume-role profiles (sts:AssumeRole with a source
// profile, the environment, ECS or IMDS as the source; an MFA-requiring
// profile is refused exactly as the default chain refuses it), SSO (the CLI's
// cached access token plus sso:GetRoleCredentials), the `aws login` session
// (pi_bedrock_login.go) and the EC2 instance metadata service.
//
// Precedence follows the SDK: a set AWS_PROFILE makes the profile authoritative
// (the environment's static keys are skipped), then the environment's static
// keys, then the profile chain, then the web-identity environment variables,
// then the container endpoint, then IMDS.
//
// Endpoint overrides are the SDK's own (AWS_ENDPOINT_URL_STS,
// AWS_ENDPOINT_URL_SSO, AWS_ENDPOINT_URL, AWS_EC2_METADATA_SERVICE_ENDPOINT), so
// every source can be exercised against a local server.

package llmpiai

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// awsCredential is one resolved AWS credential set.
type awsCredential struct {
	AccessKey    string
	SecretKey    string
	SessionToken string
	Expiration   time.Time
}

// awsDefaultIMDSEndpoint is the SDK's default IMDS endpoint.
const awsDefaultIMDSEndpoint = "http://169.254.169.254"

// awsMetadataTimeout bounds one metadata probe (the SDK's default request
// timeout).
const awsMetadataTimeout = 1 * time.Second

// awsProfile is one merged profile section (credentials file wins over config).
type awsProfile map[string]string

// readAWSProfiles reads the shared credentials file and the config file.
func readAWSProfiles(env map[string]string) map[string]awsProfile {
	profiles := map[string]awsProfile{}
	read := func(path, prefix string) {
		for name, section := range parseINIFile(path) {
			trimmed := strings.TrimSpace(strings.TrimPrefix(name, prefix))
			if trimmed == "" || strings.HasPrefix(name, "sso-session ") {
				continue
			}
			merged := profiles[trimmed]
			if merged == nil {
				merged = awsProfile{}
				profiles[trimmed] = merged
			}
			for key, value := range section {
				merged[key] = value
			}
		}
	}
	read(awsPath(env, "AWS_SHARED_CREDENTIALS_FILE", "~/.aws/credentials"), "")
	read(awsPath(env, "AWS_CONFIG_FILE", "~/.aws/config"), "profile ")
	return profiles
}

// awsSSOProfiles reads the [sso-session <name>] sections separately.
func readAWSSSOSessions(env map[string]string) map[string]awsProfile {
	sessions := map[string]awsProfile{}
	for name, section := range parseINIFile(awsPath(env, "AWS_CONFIG_FILE", "~/.aws/config")) {
		if !strings.HasPrefix(name, "sso-session ") {
			continue
		}
		sessions[strings.TrimSpace(strings.TrimPrefix(name, "sso-session "))] = section
	}
	return sessions
}

// awsPath resolves an AWS file path (env override, then `~`-relative default).
func awsPath(env map[string]string, name, fallback string) string {
	if value := providerEnv(name, env); value != "" {
		return value
	}
	home, err := awsHomeDir(env)
	if err != nil {
		return ""
	}
	return filepath.Join(home, strings.TrimPrefix(fallback, "~/"))
}

// awsHomeDir is the SDK's getHomeDir: the resolved HOME, then the process's.
func awsHomeDir(env map[string]string) (string, error) {
	if value := providerEnv("HOME", env); value != "" {
		return value, nil
	}
	return os.UserHomeDir()
}

// parseINIFile reads an INI file into section → key map. Section order is not
// needed; AWS profile resolution reads named sections only.
func parseINIFile(path string) map[string]map[string]string {
	out := map[string]map[string]string{}
	if path == "" {
		return out
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	section := ""
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			if out[section] == nil {
				out[section] = map[string]string{}
			}
			continue
		}
		if section == "" {
			continue
		}
		name, value, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		out[section][strings.TrimSpace(name)] = strings.TrimSpace(value)
	}
	return out
}

// awsEndpointOverride is the SDK's configured-endpoint lookup:
// AWS_ENDPOINT_URL_<SERVICE>, then AWS_ENDPOINT_URL.
func awsEndpointOverride(env map[string]string, service string) string {
	if value := providerEnv("AWS_ENDPOINT_URL_"+strings.ToUpper(service), env); value != "" {
		return strings.TrimRight(value, "/")
	}
	if value := providerEnv("AWS_ENDPOINT_URL", env); value != "" {
		return strings.TrimRight(value, "/")
	}
	return ""
}

// awsRegion resolves the STS/SSO region the credential exchange runs in.
func awsRegion(env map[string]string) string {
	for _, name := range []string{"AWS_REGION", "AWS_DEFAULT_REGION"} {
		if value := providerEnv(name, env); value != "" {
			return value
		}
	}
	return "us-east-1"
}

// resolveAWSChain is the SDK's defaultProvider for the network-capable sources.
func resolveAWSChain(env map[string]string, client *http.Client) (awsCredential, error) {
	if client == nil {
		client = http.DefaultClient
	}
	profile := providerEnv("AWS_PROFILE", env)
	if profile == "" {
		if credential, ok := awsStaticEnvCredentials(env); ok {
			return credential, nil
		}
	} else {
		credential, err := resolveAWSProfile(profile, env, client, nil, true)
		if err == nil {
			return credential, nil
		}
		if !isAWSTryNextLink(err) {
			return awsCredential{}, err
		}
	}
	if tokenFile := providerEnv("AWS_WEB_IDENTITY_TOKEN_FILE", env); tokenFile != "" {
		return awsWebIdentityFromEnv(tokenFile, env, client)
	}
	if credential, ok, err := awsContainerCredentials(env, client); ok {
		return credential, err
	}
	return awsInstanceMetadataCredentials(env, client)
}

// resolveAWSProfile is fromIni's resolveProfileData for one profile name.
func resolveAWSProfile(name string, env map[string]string, client *http.Client, visited map[string]bool, allowEnvSource bool) (awsCredential, error) {
	if visited == nil {
		visited = map[string]bool{}
	}
	if visited[name] {
		return awsCredential{}, fmt.Errorf("Detected a cycle attempting to resolve credentials for profile %s. Profiles visited: %s",
			name, strings.Join(sortedStringKeys(visited), ", "))
	}
	visited[name] = true
	profiles := readAWSProfiles(env)
	profile := profiles[name]
	if profile == nil {
		return awsCredential{}, awsTryNextLink("Profile %s not found in credentials files", name)
	}
	// resolveProfileData's order: an assume-role profile with a source, static
	// keys, a web identity, credential_process, SSO, then an aws login session.
	if profile["role_arn"] != "" && (profile["source_profile"] != "" || profile["credential_source"] != "") {
		return awsResolveAssumeRole(name, profile, env, client, visited)
	}
	if profile["aws_access_key_id"] != "" && profile["aws_secret_access_key"] != "" {
		return awsCredential{
			AccessKey: profile["aws_access_key_id"], SecretKey: profile["aws_secret_access_key"],
			SessionToken: profile["aws_session_token"],
		}, nil
	}
	if profile["web_identity_token_file"] != "" && profile["role_arn"] != "" {
		token, err := os.ReadFile(expandHome(profile["web_identity_token_file"]))
		if err != nil {
			return awsCredential{}, err
		}
		// The token file's content is sent verbatim (a trailing newline included),
		// exactly as the SDK reads it.
		return awsAssumeRoleWithWebIdentity(profile["role_arn"], profile["role_session_name"], string(token), env, client)
	}
	if command := profile["credential_process"]; command != "" {
		return awsProcessCredentials(name, command)
	}
	// SSO: a profile pointing at an sso session never carries keys.
	if hasAWSSSOFields(profile) {
		return awsSSOCredentials(name, profile, env, client)
	}
	if session := profile["login_session"]; session != "" {
		return awsLoginCredentials(name, session, profile, env, client)
	}
	if profile["role_arn"] == "" {
		return awsCredential{}, awsTryNextLink("Profile %s has no credentials, role_arn, credential_process or SSO fields", name)
	}
	// AssumeRole with no source of its own: when this profile is the source of
	// another role (allowEnvSource), the environment supplies the keys.
	if credential, ok := awsStaticEnvCredentials(env); ok && allowEnvSource {
		return awsAssumeRole(name, profile, credential, env, client)
	}
	return awsCredential{}, awsTryNextLink("Profile %s assumes a role but names no source_profile or credential_source", name)
}

// awsResolveAssumeRole is the source-profile / credential_source half of
// resolveAssumeRoleCredentials.
func awsResolveAssumeRole(name string, profile awsProfile, env map[string]string, client *http.Client, visited map[string]bool) (awsCredential, error) {
	var source awsCredential
	switch {
	case profile["source_profile"] != "":
		resolved, err := resolveAWSProfile(profile["source_profile"], env, client, visited, false)
		if err != nil {
			return awsCredential{}, err
		}
		source = resolved
	default:
		resolved, err := awsCredentialSource(profile["credential_source"], env, client)
		if err != nil {
			return awsCredential{}, err
		}
		source = resolved
	}
	return awsAssumeRole(name, profile, source, env, client)
}

// awsCredentialSource is resolveCredentialSource.
func awsCredentialSource(kind string, env map[string]string, client *http.Client) (awsCredential, error) {
	switch kind {
	case "Environment":
		credential, ok := awsStaticEnvCredentials(env)
		if !ok {
			return awsCredential{}, fmt.Errorf("credential_source=Environment requires AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY")
		}
		return credential, nil
	case "Ec2InstanceMetadata":
		return awsInstanceMetadataCredentials(env, client)
	case "EcsContainer":
		if credential, ok, err := awsContainerCredentials(env, client); ok {
			return credential, err
		}
		return awsCredential{}, fmt.Errorf("credential_source=EcsContainer requires AWS_CONTAINER_CREDENTIALS_RELATIVE_URI or AWS_CONTAINER_CREDENTIALS_FULL_URI")
	}
	return awsCredential{}, fmt.Errorf("unsupported credential_source %q", kind)
}

// awsStaticEnvCredentials is fromEnv.
func awsStaticEnvCredentials(env map[string]string) (awsCredential, bool) {
	access := providerEnv("AWS_ACCESS_KEY_ID", env)
	secret := providerEnv("AWS_SECRET_ACCESS_KEY", env)
	if access == "" || secret == "" {
		return awsCredential{}, false
	}
	return awsCredential{AccessKey: access, SecretKey: secret, SessionToken: providerEnv("AWS_SESSION_TOKEN", env)}, true
}

// hasAWSSSOFields is isSsoProfile.
func hasAWSSSOFields(profile awsProfile) bool {
	for _, name := range []string{"sso_start_url", "sso_account_id", "sso_session", "sso_region", "sso_role_name"} {
		if profile[name] != "" {
			return true
		}
	}
	return false
}

// awsTryNextLink marks "this source has nothing, try the next one", the SDK's
// CredentialsProviderError{t tryNextLink: true}.
type awsTryNextLinkError struct{ message string }

func (e *awsTryNextLinkError) Error() string { return e.message }

func awsTryNextLink(format string, args ...any) error {
	return &awsTryNextLinkError{message: fmt.Sprintf(format, args...)}
}

func isAWSTryNextLink(err error) bool {
	_, ok := err.(*awsTryNextLinkError)
	return ok
}

// awsWebIdentityFromEnv is fromTokenFile: the environment's token file plus the
// role it should be exchanged for.
func awsWebIdentityFromEnv(tokenFile string, env map[string]string, client *http.Client) (awsCredential, error) {
	raw, err := os.ReadFile(expandHome(tokenFile))
	if err != nil {
		return awsCredential{}, err
	}
	roleARN := providerEnv("AWS_ROLE_ARN", env)
	if roleARN == "" {
		return awsCredential{}, fmt.Errorf("AWS_ROLE_ARN is required with AWS_WEB_IDENTITY_TOKEN_FILE")
	}
	return awsAssumeRoleWithWebIdentity(roleARN, providerEnv("AWS_ROLE_SESSION_NAME", env), string(raw), env, client)
}

// awsAssumeRole is the STS AssumeRole call fromIni performs for a role profile.
func awsAssumeRole(name string, profile awsProfile, source awsCredential, env map[string]string, client *http.Client) (awsCredential, error) {
	// An MFA-requiring profile stops here: the SDK's default chain supplies no
	// mfaCodeProvider (the error is terminal, not tryNextLink).
	if mfaSerial := profile["mfa_serial"]; mfaSerial != "" {
		return awsCredential{}, fmt.Errorf("Profile %s requires multi-factor authentication, but no MFA code callback was provided.", name)
	}
	region := profile["region"]
	if region == "" {
		region = awsRegion(env)
	}
	sessionName := profile["role_session_name"]
	if sessionName == "" {
		sessionName = fmt.Sprintf("aws-sdk-js-%d", time.Now().UnixMilli())
	}
	duration := profile["duration_seconds"]
	if duration == "" {
		duration = "3600"
	}
	// Member order is the STS service model's: the SDK's form body is
	// serialized member by member, not sorted.
	fields := []awsQueryField{
		{"Action", "AssumeRole"},
		{"Version", "2011-06-15"},
		{"RoleArn", profile["role_arn"]},
		{"RoleSessionName", sessionName},
		{"DurationSeconds", duration},
	}
	if externalID := profile["external_id"]; externalID != "" {
		fields = append(fields, awsQueryField{"ExternalId", externalID})
	}
	return awsSTSCall(fields, region, source, env, client)
}

// awsAssumeRoleWithWebIdentity is the STS exchange for a web identity token.
func awsAssumeRoleWithWebIdentity(roleARN, sessionName, token string, env map[string]string, client *http.Client) (awsCredential, error) {
	if sessionName == "" {
		sessionName = fmt.Sprintf("aws-sdk-js-session-%d", time.Now().UnixMilli())
	}
	fields := []awsQueryField{
		{"Action", "AssumeRoleWithWebIdentity"},
		{"Version", "2011-06-15"},
		{"RoleArn", roleARN},
		{"RoleSessionName", sessionName},
		{"WebIdentityToken", token},
	}
	return awsSTSCall(fields, awsRegion(env), awsCredential{}, env, client)
}

// awsQueryField is one member of an AWS query-protocol request body.
type awsQueryField struct {
	name  string
	value string
}

// awsQueryBody serializes the fields in order (the SDK's member order).
func awsQueryBody(fields []awsQueryField) string {
	parts := make([]string, 0, len(fields))
	for _, field := range fields {
		parts = append(parts, awsQueryEscape(field.name)+"="+awsQueryEscape(field.value))
	}
	return strings.Join(parts, "&")
}

// awsQueryEscape is the query protocol's form encoding (a space is %20, not +).
func awsQueryEscape(value string) string {
	var b strings.Builder
	for _, r := range []byte(value) {
		switch {
		case (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.' || r == '~':
			b.WriteByte(r)
		default:
			fmt.Fprintf(&b, "%%%02X", r)
		}
	}
	return b.String()
}

// awsSTSCall posts one STS query request and decodes the XML credentials.
func awsSTSCall(fields []awsQueryField, region string, signer awsCredential, env map[string]string, client *http.Client) (awsCredential, error) {
	endpoint := awsEndpointOverride(env, "sts")
	if endpoint == "" {
		endpoint = "https://sts." + region + ".amazonaws.com"
	}
	body := awsQueryBody(fields)
	request, err := http.NewRequest(http.MethodPost, endpoint+"/", strings.NewReader(body))
	if err != nil {
		return awsCredential{}, err
	}
	request.Header.Set("content-type", "application/x-www-form-urlencoded")
	if signer.AccessKey != "" {
		signBedrockRequestAt(request, bedrockCredentials{
			accessKey: signer.AccessKey, secretKey: signer.SecretKey, sessionToken: signer.SessionToken,
		}, []byte(body), region, "sts", time.Now().UTC())
	}
	response, err := client.Do(request)
	if err != nil {
		return awsCredential{}, err
	}
	defer response.Body.Close()
	responseBody := readAllString(response.Body)
	if response.StatusCode != http.StatusOK {
		return awsCredential{}, fmt.Errorf("sts %s: %s", response.Status, strings.TrimSpace(responseBody))
	}
	values := awsXMLValues(responseBody)
	access := values["AccessKeyId"]
	secret := values["SecretAccessKey"]
	if access == "" || secret == "" {
		return awsCredential{}, fmt.Errorf("sts response carried no credentials")
	}
	credential := awsCredential{AccessKey: access, SecretKey: secret, SessionToken: values["SessionToken"]}
	if expiration := values["Expiration"]; expiration != "" {
		if parsed, err := time.Parse(time.RFC3339, expiration); err == nil {
			credential.Expiration = parsed
		}
	}
	return credential, nil
}

// awsXMLValues collects the leaf element texts of an STS XML document by local
// name (the response's leaves are unique: AccessKeyId, SecretAccessKey, ...).
func awsXMLValues(body string) map[string]string {
	out := map[string]string{}
	decoder := xml.NewDecoder(strings.NewReader(body))
	var stack []string
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch element := token.(type) {
		case xml.StartElement:
			stack = append(stack, element.Name.Local)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			text := strings.TrimSpace(string(element))
			if text == "" || len(stack) == 0 {
				continue
			}
			name := stack[len(stack)-1]
			if _, seen := out[name]; !seen {
				out[name] = text
			}
		}
	}
	return out
}

// --- credential_process -----------------------------------------------------
//
// @aws-sdk/credential-provider-process: the profile names a command, the SDK
// runs it through the platform shell and reads the credential JSON from its
// stdout. Validation and error texts are the package's own.

// awsCredentialProcessOutput is one credential_process answer. The key pair is
// pointers so "absent" stays distinguishable from "empty", as the SDK's
// undefined checks treat them differently.
type awsCredentialProcessOutput struct {
	Version         any     `json:"Version"`
	AccessKeyID     *string `json:"AccessKeyId"`
	SecretAccessKey *string `json:"SecretAccessKey"`
	SessionToken    string  `json:"SessionToken"`
	Expiration      string  `json:"Expiration"`
	AccountID       string  `json:"AccountId"`
	CredentialScope string  `json:"CredentialScope"`
}

// awsProcessCredentials is credential-provider-process' resolveProcessCredentials.
// The profile's `aws_account_id` fallback fills the SDK's account id, which this
// build's credential carries no separate field for (SigV4 needs no account id).
func awsProcessCredentials(name, command string) (awsCredential, error) {
	stdout, stderr, err := awsRunCredentialProcess(command)
	if err != nil {
		// child_process' exec error: "Command failed: <command>\n<stderr>".
		message := strings.TrimSpace("Command failed: " + command + "\n" + stderr)
		if message == "" {
			message = err.Error()
		}
		return awsCredential{}, errors.New(message)
	}
	var parsed awsCredentialProcessOutput
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &parsed); err != nil {
		return awsCredential{}, fmt.Errorf("Profile %s credential_process returned invalid JSON.", name)
	}
	if version, ok := parsed.Version.(float64); !ok || version != 1 {
		return awsCredential{}, fmt.Errorf("Profile %s credential_process did not return Version 1.", name)
	}
	if parsed.AccessKeyID == nil || parsed.SecretAccessKey == nil {
		return awsCredential{}, fmt.Errorf("Profile %s credential_process returned invalid credentials.", name)
	}
	credential := awsCredential{
		AccessKey:    *parsed.AccessKeyID,
		SecretKey:    *parsed.SecretAccessKey,
		SessionToken: parsed.SessionToken,
	}
	if parsed.Expiration != "" {
		// `new Date(value) < now` — an unparseable timestamp compares false, so
		// the SDK keeps the credentials (with an invalid expiry); this build
		// keeps them without one.
		if expiration, err := awsParseTime(parsed.Expiration); err == nil {
			if expiration.Before(time.Now()) {
				return awsCredential{}, fmt.Errorf("Profile %s credential_process returned expired credentials.", name)
			}
			credential.Expiration = expiration
		}
	}
	return credential, nil
}

// awsRunCredentialProcess runs the profile's command the way child_process'
// exec does: through the platform shell, capturing stdout and stderr.
func awsRunCredentialProcess(command string) (stdout, stderr string, err error) {
	var shell *exec.Cmd
	if runtime.GOOS == "windows" {
		shell = exec.Command("cmd", "/d", "/s", "/c", command)
	} else {
		shell = exec.Command("sh", "-c", command)
	}
	var out, errOut strings.Builder
	shell.Stdout = &out
	shell.Stderr = &errOut
	// The SDK's exec inherits the process environment (which carries the
	// session's variables), not a filtered copy.
	shell.Env = os.Environ()
	err = shell.Run()
	return out.String(), errOut.String(), err
}

// awsParseTime reads an ISO 8601 timestamp (Date.parse).
func awsParseTime(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z0700"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q", value)
}

// awsSSOCredentials is fromSSO over the CLI's cached access token.
func awsSSOCredentials(name string, profile awsProfile, env map[string]string, client *http.Client) (awsCredential, error) {
	startURL := profile["sso_start_url"]
	region := profile["sso_region"]
	if sessionName := profile["sso_session"]; sessionName != "" {
		session := readAWSSSOSessions(env)[sessionName]
		if session == nil {
			return awsCredential{}, fmt.Errorf("sso-session %s not found in the shared config file", sessionName)
		}
		if startURL == "" {
			startURL = session["sso_start_url"]
		}
		if region == "" {
			region = session["sso_region"]
		}
	}
	accountID := profile["sso_account_id"]
	roleName := profile["sso_role_name"]
	if startURL == "" || region == "" || accountID == "" || roleName == "" {
		return awsCredential{}, fmt.Errorf("profile %s needs sso_start_url, sso_region, sso_account_id and sso_role_name", name)
	}
	token, err := awsSSOCachedToken(startURL, env)
	if err != nil {
		return awsCredential{}, err
	}
	endpoint := awsEndpointOverride(env, "sso")
	if endpoint == "" {
		endpoint = "https://portal.sso." + region + ".amazonaws.com"
	}
	request, err := http.NewRequest(http.MethodGet, endpoint+"/federation/credentials", nil)
	if err != nil {
		return awsCredential{}, err
	}
	query := request.URL.Query()
	query.Set("role_name", roleName)
	query.Set("account_id", accountID)
	request.URL.RawQuery = query.Encode()
	request.Header.Set("x-amz-sso_bearer_token", token)
	response, err := client.Do(request)
	if err != nil {
		return awsCredential{}, err
	}
	defer response.Body.Close()
	body := readAllString(response.Body)
	if response.StatusCode != http.StatusOK {
		return awsCredential{}, fmt.Errorf("sso %s: %s", response.Status, strings.TrimSpace(body))
	}
	parsed, err := jsonParse(body)
	if err != nil {
		return awsCredential{}, fmt.Errorf("sso response: %w", err)
	}
	roleCredentials := objField(parsed, "roleCredentials")
	if roleCredentials == nil {
		return awsCredential{}, fmt.Errorf("sso response carried no roleCredentials")
	}
	access, _ := strField(roleCredentials, "accessKeyId")
	secret, _ := strField(roleCredentials, "secretAccessKey")
	sessionToken, _ := strField(roleCredentials, "sessionToken")
	if access == "" || secret == "" {
		return awsCredential{}, fmt.Errorf("sso response carried no credentials")
	}
	credential := awsCredential{AccessKey: access, SecretKey: secret, SessionToken: sessionToken}
	if expiration, ok := numField(roleCredentials, "expiration"); ok && expiration > 0 {
		credential.Expiration = time.UnixMilli(int64(expiration))
	}
	return credential, nil
}

// awsSSOCachedToken reads the CLI's cached SSO access token for a start URL.
func awsSSOCachedToken(startURL string, env map[string]string) (string, error) {
	home, err := awsHomeDir(env)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".aws", "sso", "cache")
	sum := sha1.Sum([]byte(startURL))
	candidates := []string{hex.EncodeToString(sum[:]) + ".json"}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") && !containsString(candidates, entry.Name()) {
				candidates = append(candidates, entry.Name())
			}
		}
	}
	for _, name := range candidates {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		parsed, err := jsonParse(string(raw))
		if err != nil {
			continue
		}
		if url, _ := strField(parsed, "startUrl"); url != "" && url != startURL {
			continue
		}
		token, _ := strField(parsed, "accessToken")
		if token == "" {
			continue
		}
		if expiresAt, ok := strField(parsed, "expiresAt"); ok && expiresAt != "" {
			if parsedTime, err := time.Parse(time.RFC3339, expiresAt); err == nil && parsedTime.Before(time.Now()) {
				return "", fmt.Errorf("the SSO session for %s has expired; run aws sso login", startURL)
			}
		}
		return token, nil
	}
	return "", fmt.Errorf("no cached SSO token for %s; run aws sso login", startURL)
}

// awsContainerCredentials is fromContainerMetadata / fromHttp.
func awsContainerCredentials(env map[string]string, client *http.Client) (awsCredential, bool, error) {
	endpoint := ""
	if full := providerEnv("AWS_CONTAINER_CREDENTIALS_FULL_URI", env); full != "" {
		endpoint = full
	} else if relative := providerEnv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", env); relative != "" {
		endpoint = "http://169.254.170.2" + relative
	} else {
		return awsCredential{}, false, nil
	}
	request, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return awsCredential{}, true, err
	}
	if token := providerEnv("AWS_CONTAINER_AUTHORIZATION_TOKEN", env); token != "" {
		request.Header.Set("authorization", token)
	} else if tokenFile := providerEnv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", env); tokenFile != "" {
		if raw, err := os.ReadFile(expandHome(tokenFile)); err == nil {
			request.Header.Set("authorization", strings.TrimSpace(string(raw)))
		}
	}
	response, err := client.Do(request)
	if err != nil {
		return awsCredential{}, true, err
	}
	defer response.Body.Close()
	body := readAllString(response.Body)
	if response.StatusCode != http.StatusOK {
		return awsCredential{}, true, fmt.Errorf("container credentials %s: %s", response.Status, strings.TrimSpace(body))
	}
	return parseAWSCredentialJSON(body, true)
}

// awsInstanceMetadataCredentials is fromInstanceMetadata (IMDSv2 with the
// session token, falling back to IMDSv1 when the token endpoint is refused).
func awsInstanceMetadataCredentials(env map[string]string, client *http.Client) (awsCredential, error) {
	if disabled := providerEnv("AWS_EC2_METADATA_DISABLED", env); disabled != "" && disabled != "false" {
		return awsCredential{}, fmt.Errorf("EC2 Instance Metadata Service access disabled")
	}
	endpoint := providerEnv("AWS_EC2_METADATA_SERVICE_ENDPOINT", env)
	if endpoint == "" {
		endpoint = awsDefaultIMDSEndpoint
	}
	endpoint = strings.TrimRight(endpoint, "/")
	// The SDK bounds these probes at one second; without it an unreachable
	// link-local address would stall the first request for a TCP timeout.
	metadataClient := &http.Client{Transport: client.Transport, Timeout: awsMetadataTimeout}
	token := ""
	{
		request, err := http.NewRequest(http.MethodPut, endpoint+"/latest/api/token", nil)
		if err != nil {
			return awsCredential{}, err
		}
		request.Header.Set("x-aws-ec2-metadata-token-ttl-seconds", "21600")
		if response, err := metadataClient.Do(request); err == nil {
			token = strings.TrimSpace(readAllString(response.Body))
			response.Body.Close()
			if response.StatusCode != http.StatusOK {
				token = ""
			}
		}
	}
	get := func(path string) (string, error) {
		request, err := http.NewRequest(http.MethodGet, endpoint+path, nil)
		if err != nil {
			return "", err
		}
		if token != "" {
			request.Header.Set("x-aws-ec2-metadata-token", token)
		}
		response, err := metadataClient.Do(request)
		if err != nil {
			return "", err
		}
		defer response.Body.Close()
		body := readAllString(response.Body)
		if response.StatusCode != http.StatusOK {
			return "", fmt.Errorf("imds %s: %s", response.Status, strings.TrimSpace(body))
		}
		return body, nil
	}
	roles, err := get("/latest/meta-data/iam/security-credentials/")
	if err != nil {
		return awsCredential{}, err
	}
	role := strings.TrimSpace(strings.Split(strings.TrimSpace(roles), "\n")[0])
	if role == "" {
		return awsCredential{}, fmt.Errorf("imds listed no instance profile")
	}
	body, err := get("/latest/meta-data/iam/security-credentials/" + url.PathEscape(role))
	if err != nil {
		return awsCredential{}, err
	}
	credential, _, err := parseAWSCredentialJSON(body, false)
	return credential, err
}

// parseAWSCredentialJSON decodes the shared container/IMDS credential document.
func parseAWSCredentialJSON(body string, codeField bool) (awsCredential, bool, error) {
	parsed, err := jsonParse(body)
	if err != nil {
		return awsCredential{}, true, err
	}
	if codeField {
		if code, _ := strField(parsed, "Code"); code != "" && code != "Success" {
			return awsCredential{}, true, fmt.Errorf("container credentials: %s", code)
		}
	}
	access, _ := strField(parsed, "AccessKeyId")
	secret, _ := strField(parsed, "SecretAccessKey")
	if access == "" || secret == "" {
		return awsCredential{}, true, fmt.Errorf("credential document carried no credentials")
	}
	sessionToken, _ := strField(parsed, "Token")
	credential := awsCredential{AccessKey: access, SecretKey: secret, SessionToken: sessionToken}
	if expiration, ok := strField(parsed, "Expiration"); ok && expiration != "" {
		if parsedTime, err := time.Parse(time.RFC3339, expiration); err == nil {
			credential.Expiration = parsedTime
		}
	}
	return credential, true, nil
}

// expandHome resolves a leading `~/`.
func expandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[2:])
}

func sortedStringKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func containsString(list []string, value string) bool {
	for _, entry := range list {
		if entry == value {
			return true
		}
	}
	return false
}
