package aws_test

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/aws"
)

const (
	auditRole = "arn:aws:iam::" + accountId + ":role/audit"

	// login is a profile that is signed in with "aws login".
	login = "[profile me]\nlogin_session = " + user + "\n"
	audit = "[profile audit]\nrole_arn = " + auditRole + "\nsource_profile = me\n"
)

// sts is a made-up STS on this computer. It notes each operation with the role and the external
// ID that were asked for, and the key and the Region of the signature.
type sts struct {
	t *testing.T

	mutex sync.Mutex
	asked []string
}

func (s *sts) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	_, signed, _ := strings.Cut(request.Header.Get("Authorization"), "Credential=")
	scope := strings.Split(signed+"///", "/")
	action, role := request.FormValue("Action"), request.FormValue("RoleArn")
	s.mutex.Lock()
	s.asked = append(s.asked, strings.Join(strings.Fields(action+" "+role+" "+request.FormValue("ExternalId")), " ")+" by "+scope[0]+" in "+scope[2])
	s.mutex.Unlock()
	w.Header().Set("Content-Type", "text/xml")
	body := caller("arn:aws:sts::" + accountId + ":assumed-role/audit/me").body
	if action == "AssumeRole" {
		body = `<AssumeRoleResponse><AssumeRoleResult><Credentials><AccessKeyId>ROLE</AccessKeyId><SecretAccessKey>made-up</SecretAccessKey>` +
			`<SessionToken>made-up</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials></AssumeRoleResult></AssumeRoleResponse>`
	}
	if _, err := io.WriteString(w, body); err != nil {
		s.t.Errorf("answer the request: %v", err)
	}
}

// TestRoleOfALogin covers "Credentials stay native" in the design for a role whose source
// profile is signed in with "aws login", which the SDK refuses. It runs in a process of its own,
// because the SDK reads the environment.
func TestRoleOfALogin(t *testing.T) {
	t.Parallel()

	if os.Getenv("DISCO_AWS_TEST_OPEN") == "1" {
		options := map[string]string{"profile": "audit"}
		if os.Getenv("AWS_PROFILE") != "" {
			options = nil
		}
		session, err := aws.New().Open(t.Context(), options)
		if err != nil {
			t.Fatalf("Open gave the code %s and the error %v", plugin.ErrorCode(err), err)
		}
		t.Fatalf("Open signed in as %s", session.Identity().PrincipalId)
	}
	const refused = "the code Internal "
	signedIn := "signed in as " + auditRole
	inTheUsual := []string{"AssumeRole " + auditRole + " by LOGIN in us-east-1", "GetCallerIdentity by ROLE in us-east-1"}
	first, last := "arn:aws:iam::"+accountId+":role/first", "arn:aws:iam::"+accountId+":role/last"
	chain := "[profile first]\nrole_arn = " + first + "\nsource_profile = me\n[profile audit]\nrole_arn = " + last + "\nsource_profile = first\n"
	for name, one := range map[string]struct {
		config, credentials, says string
		notSignedIn, byVariable   bool
		asked                     []string
	}{
		"ARole":                     {config: login + audit, says: signedIn, asked: inTheUsual},
		"ARoleInTheCredentialsFile": {config: login, credentials: strings.Replace(audit, "profile ", "", 1), says: signedIn, asked: inTheUsual},
		"TheDefaultProfile":         {config: strings.Replace(login, "profile me", "default", 1) + strings.Replace(audit, "= me", "= default", 1), says: signedIn, asked: inTheUsual},
		"AProfileOfTheEnvironment":  {config: login + audit, byVariable: true, says: signedIn, asked: inTheUsual},
		"NoSavedLogin":              {config: login + audit, notSignedIn: true, says: "the code CredentialsExpired "},
		"TheSettingsOfTheRole": {config: login + audit + "external_id = zoo\nregion = eu-west-1\n", says: signedIn, asked: []string{
			"AssumeRole " + auditRole + " zoo by LOGIN in eu-west-1", "GetCallerIdentity by ROLE in eu-west-1",
		}},
		// The SDK names the role that is nearest to the sign-in, and not that of the profile. The
		// section with no "profile" before its name is one that the SDK does not read.
		"AChainOfRoles": {config: login + chain + "[audit]\nrole_arn = " + first + "\nsource_profile = me\n", says: signedIn, asked: []string{
			"AssumeRole " + first + " by LOGIN in us-east-1", "AssumeRole " + last + " by ROLE in us-east-1", "GetCallerIdentity by ROLE in us-east-1",
		}},
		"ASourceWithNoCredentials": {config: "[profile me]\nregion = us-east-1\n" + audit, says: refused},
		"NoSourceProfile":          {config: audit, says: refused},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			home := t.TempDir()
			write(t, home+"/config", one.config)
			write(t, home+"/credentials", one.credentials)
			if !one.notSignedIn {
				sum := sha256.Sum256([]byte(user))
				write(t, home+"/login/"+hex.EncodeToString(sum[:])+".json", `{"accessToken": {"accessKeyId": "LOGIN", "secretAccessKey": "made-up", "sessionToken": "made-up", "accountId": "`+accountId+
					`", "expiresAt": "2099-01-01T00:00:00Z"}, "refreshToken": "made-up", "clientId": "made-up", "dpopKey": "made-up"}`)
			}
			temporary := t.TempDir()
			answers := &sts{t: t}
			server := httptest.NewServer(answers)
			t.Cleanup(server.Close)
			command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRoleOfALogin$") //nolint:gosec // the test's own program
			command.Env = []string{
				"DISCO_AWS_TEST_OPEN=1", "HOME=" + home, "AWS_CONFIG_FILE=" + home + "/config", "AWS_SHARED_CREDENTIALS_FILE=" + home + "/credentials",
				"AWS_LOGIN_CACHE_DIRECTORY=" + home + "/login", "AWS_ENDPOINT_URL_STS=" + server.URL, "AWS_EC2_METADATA_DISABLED=true",
			}
			command.Env = append(command.Env, "TMPDIR="+temporary)
			if one.byVariable {
				command.Env = append(command.Env, "AWS_PROFILE=audit")
			}
			out, err := command.CombinedOutput()
			if err == nil || !strings.Contains(string(out), one.says) {
				t.Errorf("Open gave %v and said:\n%s\nwant %q", err, out, one.says)
			}
			if left, err := os.ReadDir(temporary); err != nil || len(left) > 0 {
				t.Errorf("Open left the temporary files %v (%v)", left, err)
			}
			if got := strings.Join(answers.asked, "\n"); got != strings.Join(one.asked, "\n") {
				t.Errorf("STS was asked for:\n%s\nwant:\n%s", got, strings.Join(one.asked, "\n"))
			}
		})
	}
}

// write writes a file with its folder.
func write(t *testing.T, path, text string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("make the folder: %v", err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatalf("write the file: %v", err)
	}
}
