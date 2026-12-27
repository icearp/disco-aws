//go:build sandbox

package live_test

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	trusts       = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":["lambda.amazonaws.com","ec2.amazonaws.com"]},"Action":"sts:AssumeRole"}]}`
	trustsTurned = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":["ec2.amazonaws.com","lambda.amazonaws.com"]},"Action":"sts:AssumeRole"}]}`
	allows       = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"%s","Resource":"*"}]}`

	corsOfOne = `{"AllowedMethods":["GET"],"AllowedOrigins":["https://one.example"]}`
	corsOfTwo = `{"AllowedMethods":["PUT"],"AllowedOrigins":["https://two.example"]}`
	tagged    = "Key=disco-live,Value=temporary"
	tagsOf    = "ResourceType=%s,Tags=[{Key=disco-live,Value=temporary},{Key=Name,Value=disco-live-%s}]"
	givesUp   = 60 * time.Second
)

// TestALiveAccount covers the check of build step 3 in the design: a scripted run of creates,
// edits, deletes, a replacement, a tag change and a list reorder logs exactly the changes
// expected, a second scan of the unchanged account logs none, and the one resource that the
// scanning role cannot read is unread and does not stop its unit. The usage of a quota that
// moved is no change here.
func TestALiveAccount(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"DISCO", "DISCO_LIVE_PLUGIN", "DISCO_LIVE_PROFILE", "DISCO_LIVE_SCAN_PROFILE", "DISCO_LIVE_SCAN_ROLE"} {
		if os.Getenv(name) == "" {
			t.Fatalf("%s is not set. The Makefile says what it is, at the target sandbox", name)
		}
	}
	a := &account{t: t, folder: t.TempDir(), profile: os.Getenv("DISCO_LIVE_PROFILE")}
	t.Cleanup(a.clean)
	a.install()
	a.makeTheRole()
	scanner := a.made
	a.made = nil
	defer func() { a.made = append(scanner, a.made...) }()

	network := a.makeTheNetwork()
	a.makeTheIdentities()
	a.makeTheBucket()
	layers := a.makeTheFunction()
	a.scan("1")
	a.scan("2")
	if changes := a.changes("1"); len(changes) != 0 {
		t.Errorf("the second scan of the unchanged account logged\n%s", strings.Join(changes, "\n"))
	}

	a.changeAll(network, layers)
	a.scan("3")
	if got := a.changes("2"); !slices.Equal(got, logged()) {
		t.Errorf("the changes were logged as\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(logged(), "\n"))
	}
}

// logged is every change that changeAll makes, each as its type, the type and the name of the
// resource, and the paths of its diff, each once. What is not here is that a subnet has one address less, that
// the tags of the bucket and the principals of disco-live-turned have another order, and that the
// roles were used.
func logged() []string {
	return []string{
		"Created AWS::EC2::NetworkInterface disco-live-card",
		"Created AWS::EC2::SecurityGroupRule ",
		"Created AWS::IAM::User disco-live-created",
		"Deleted AWS::IAM::User disco-live-deleted",
		"Modified AWS::EC2::SecurityGroup disco-live-group Properties.IpPermissions[*]",
		"Modified AWS::IAM::Group disco-live-new-name Properties.Arn Properties.GetGroup.Group.Arn Properties.GetGroup.Group.GroupName Properties.GroupName ResourceName",
		"Modified AWS::IAM::ManagedPolicy disco-live-edited Properties.AttachmentCount Properties.DefaultVersionId Properties.GetPolicy.Policy.AttachmentCount Properties.GetPolicy.Policy.DefaultVersionId Properties.GetPolicy.Policy.UpdateDate Properties.GetPolicyVersion.PolicyVersion.CreateDate Properties.GetPolicyVersion.PolicyVersion.Document.Statement[*] Properties.GetPolicyVersion.PolicyVersion.VersionId Properties.ListEntitiesForPolicy.PolicyRoles[*] Properties.UpdateDate",
		"Modified AWS::IAM::Role disco-live-attached Properties.ListAttachedRolePolicies.AttachedPolicies[*] Relationships[*]",
		"Modified AWS::IAM::User disco-live-tagged Properties.GetUser.User.Tags[*] Tags.Team",
		"Modified AWS::Lambda::Function disco-live-function Properties.GetFunction.Configuration.LastModified Properties.GetFunction.Configuration.Layers[0] Properties.GetFunction.Configuration.Layers[1] Properties.GetFunction.Configuration.RevisionId Properties.LastModified Properties.Layers[0] Properties.Layers[1] Properties.RevisionId",
		"Modified AWS::S3::Bucket disco-live-bucket Properties.GetBucketCors.CORSRules[0] Properties.GetBucketCors.CORSRules[1]",
		"Renamed AWS::IAM::Group disco-live-new-name",
		"Replaced AWS::IAM::Role disco-live-replaced",
	}
}

// install puts the plugin where disco looks for one.
func (a *account) install() {
	a.t.Helper()

	folder := filepath.Join(a.folder, "disco", "plugins", "disco-aws")
	program, err := os.ReadFile(os.Getenv("DISCO_LIVE_PLUGIN")) //nolint:gosec // whoever runs the test names the file
	if err == nil {
		err = os.MkdirAll(folder, 0o700)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(folder, "disco-aws"), program, 0o700) //nolint:gosec // it is a program
	}
	if err != nil {
		a.t.Fatal(err)
	}
}

// makeTheRole makes the role that scans: it has what disco prints that a scan needs, and is
// denied one user.
func (a *account) makeTheRole() {
	a.t.Helper()

	id, role := a.aws("sts", "get-caller-identity", "--query", "Account"), os.Getenv("DISCO_LIVE_SCAN_ROLE")
	trust := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::%s:root"},"Action":"sts:AssumeRole"}]}`, id)
	a.aws("iam", "create-role", "--role-name", role, "--assume-role-policy-document", trust, "--tags", tagged)
	a.undo("iam", "delete-role", "--role-name", role)
	for i, policy := range strings.Split(strings.TrimSpace(a.disco("service-provider", "policy", "aws")), "\n\n") {
		arn := a.makePolicy(fmt.Sprintf("disco-live-scan-%d", i), a.file("policy.json", []byte(policy)))
		a.attach(role, arn)
	}
	deny := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"iam:GetUser","Resource":"arn:aws:iam::%s:user/disco-live-unread"}]}`, id)
	a.aws("iam", "put-role-policy", "--role-name", role, "--policy-name", "deny-one", "--policy-document", deny)
	a.undo("iam", "delete-role-policy", "--role-name", role, "--policy-name", "deny-one")
}

func (a *account) makePolicy(name, document string) string {
	a.t.Helper()

	arn := a.aws("iam", "create-policy", "--policy-name", name, "--policy-document", document, "--tags", tagged, "--query", "Policy.Arn")
	a.undo("iam", "delete-policy", "--policy-arn", arn)
	return arn
}

func (a *account) attach(role, policy string) {
	a.t.Helper()

	a.aws("iam", "attach-role-policy", "--role-name", role, "--policy-arn", policy)
	a.undo("iam", "detach-role-policy", "--role-name", role, "--policy-arn", policy)
}

func (a *account) makeUser(name string) {
	a.t.Helper()

	a.aws("iam", "create-user", "--user-name", name, "--tags", tagged, "Key=Team,Value=one")
	a.undo("iam", "delete-user", "--user-name", name)
}

func (a *account) makeRole(name string) string {
	a.t.Helper()

	arn := a.aws("iam", "create-role", "--role-name", name, "--assume-role-policy-document", trusts, "--tags", tagged, "--query", "Role.Arn")
	a.undo("iam", "delete-role", "--role-name", name)
	return arn
}

func (a *account) makeTheIdentities() {
	a.t.Helper()

	for _, name := range []string{"disco-live-deleted", "disco-live-tagged", "disco-live-unread"} {
		a.makeUser(name)
	}
	for _, name := range []string{"disco-live-attached", "disco-live-replaced", "disco-live-turned"} {
		a.makeRole(name)
	}
	a.aws("iam", "create-group", "--group-name", "disco-live-old-name")
	a.undo("iam", "delete-group", "--group-name", "disco-live-old-name")
	a.makePolicy("disco-live-edited", fmt.Sprintf(allows, "s3:ListAllMyBuckets"))
}

// network is what the changes need of the network.
type network struct{ subnet, group string }

func (a *account) makeTheNetwork() network {
	a.t.Helper()

	vpc := a.aws("ec2", "create-vpc", "--cidr-block", "10.77.0.0/24", "--tag-specifications", fmt.Sprintf(tagsOf, "vpc", "vpc"), "--query", "Vpc.VpcId")
	a.undo("ec2", "delete-vpc", "--vpc-id", vpc)
	subnet := a.aws("ec2", "create-subnet", "--vpc-id", vpc, "--cidr-block", "10.77.0.0/28", "--tag-specifications", fmt.Sprintf(tagsOf, "subnet", "subnet"), "--query", "Subnet.SubnetId")
	a.undo("ec2", "delete-subnet", "--subnet-id", subnet)
	group := a.aws("ec2", "create-security-group", "--group-name", "disco-live-group", "--description", "disco live test", "--vpc-id", vpc,
		"--tag-specifications", fmt.Sprintf(tagsOf, "security-group", "group"), "--query", "GroupId")
	a.undo("ec2", "delete-security-group", "--group-id", group)
	a.allow(group, "443")
	return network{subnet: subnet, group: group}
}

// allow lets a port into a security group. The rule goes with the group.
func (a *account) allow(group, port string) {
	a.t.Helper()

	a.aws("ec2", "authorize-security-group-ingress", "--group-id", group, "--protocol", "tcp", "--port", port, "--cidr", "10.77.0.0/24")
}

func (a *account) makeTheBucket() {
	a.t.Helper()

	a.bucket = "disco-live-" + strings.ToLower(rand.Text())
	a.aws("s3api", "create-bucket", "--bucket", a.bucket, "--create-bucket-configuration", "LocationConstraint="+region)
	a.undo("s3api", "delete-bucket", "--bucket", a.bucket)
	a.setTheBucket(corsOfOne+","+corsOfTwo, "{Key=disco-live,Value=temporary},{Key=Team,Value=one}")
}

func (a *account) setTheBucket(cors, tags string) {
	a.t.Helper()

	a.aws("s3api", "put-bucket-cors", "--bucket", a.bucket, "--cors-configuration", `{"CORSRules":[`+cors+`]}`)
	a.aws("s3api", "put-bucket-tagging", "--bucket", a.bucket, "--tagging", "TagSet=["+tags+"]")
}

// makeTheFunction makes a Lambda function with two layers, and returns the layers.
func (a *account) makeTheFunction() []string {
	a.t.Helper()

	role := a.makeRole("disco-live-function")
	var layers []string
	for _, name := range []string{"disco-live-one", "disco-live-two"} {
		arn := a.aws("lambda", "publish-layer-version", "--layer-name", name, "--zip-file", a.zipped(name+".py"), "--query", "LayerVersionArn")
		a.undo("lambda", "delete-layer-version", "--layer-name", name, "--version-number", arn[strings.LastIndex(arn, ":")+1:])
		layers = append(layers, arn)
	}
	create := slices.Concat([]string{
		"lambda", "create-function", "--function-name", "disco-live-function", "--runtime", "python3.13", "--handler", "main.main",
		"--role", role, "--zip-file", a.zipped("main.py"), "--tags", "disco-live=temporary", "--query", "FunctionArn", "--layers",
	}, layers)
	// Lambda refuses a new role until IAM has told it of the role.
	_, err := a.call(create...)
	for end := time.Now().Add(givesUp); err != nil && strings.Contains(err.Error(), "cannot be assumed by Lambda") && time.Now().Before(end); {
		<-time.After(2 * time.Second)
		_, err = a.call(create...)
	}
	if err != nil {
		a.t.Fatalf("create the function: %v", err)
	}
	a.undo("lambda", "delete-function", "--function-name", "disco-live-function")
	a.aws("lambda", "wait", "function-active-v2", "--function-name", "disco-live-function")
	return layers
}

// wantUnread checks that the one resource that the scanning role may list and not read has its
// one unread call, and that no other resource of any service has one. It prints no name that the
// test did not give.
func (a *account) wantUnread(number string) {
	a.t.Helper()

	type unread struct{ ResourceType, ResourceName, Operation, Code string }
	var resources []struct {
		ResourceType, ResourceName string
		Unread                     []struct{ Operation, Code string }
	}
	a.rows(&resources, "resource", "list")
	var got []unread
	for _, one := range resources {
		if !strings.HasPrefix(one.ResourceName, "disco-live-") {
			one.ResourceName = "not of this test"
		}
		for _, call := range one.Unread {
			got = append(got, unread{one.ResourceType, one.ResourceName, call.Operation, call.Code})
		}
	}
	if want := []unread{{"AWS::IAM::User", "disco-live-unread", "GetUser", "AccessDenied"}}; !slices.Equal(got, want) {
		a.t.Errorf("the unread calls of scan %s are %+v, want %+v", number, got, want)
	}
}

// changeAll makes each change that the test looks for, and some that are none.
func (a *account) changeAll(in network, layers []string) {
	a.t.Helper()

	edited := a.aws("iam", "list-policies", "--scope", "Local", "--query", "Policies[?PolicyName=='disco-live-edited'].Arn")
	a.aws("iam", "create-policy-version", "--policy-arn", edited, "--policy-document", fmt.Sprintf(allows, "s3:ListBucket"), "--set-as-default")
	a.undo("iam", "delete-policy-version", "--policy-arn", edited, "--version-id", "v1")
	a.attach("disco-live-attached", edited)
	a.aws("iam", "update-group", "--group-name", "disco-live-old-name", "--new-group-name", "disco-live-new-name")
	a.forget("disco-live-old-name")
	a.undo("iam", "delete-group", "--group-name", "disco-live-new-name")
	a.aws("iam", "tag-user", "--user-name", "disco-live-tagged", "--tags", "Key=Team,Value=two")
	a.aws("iam", "delete-role", "--role-name", "disco-live-replaced")
	a.aws("iam", "create-role", "--role-name", "disco-live-replaced", "--assume-role-policy-document", trusts, "--tags", tagged)
	a.aws("iam", "delete-user", "--user-name", "disco-live-deleted")
	a.forget("disco-live-deleted")
	a.makeUser("disco-live-created")
	a.allow(in.group, "8443")
	card := a.aws("ec2", "create-network-interface", "--subnet-id", in.subnet, "--groups", in.group, "--tag-specifications", fmt.Sprintf(tagsOf, "network-interface", "card"),
		"--query", "NetworkInterface.NetworkInterfaceId")
	a.undo("ec2", "delete-network-interface", "--network-interface-id", card)
	a.aws("lambda", "update-function-configuration", "--function-name", "disco-live-function", "--layers", layers[1], layers[0])
	a.aws("lambda", "wait", "function-updated-v2", "--function-name", "disco-live-function")

	// The order of CORS rules is content, and that of tags and of a policy's principals is not.
	a.setTheBucket(corsOfTwo+","+corsOfOne, "{Key=Team,Value=one},{Key=disco-live,Value=temporary}")
	a.aws("iam", "update-assume-role-policy", "--role-name", "disco-live-turned", "--policy-document", trustsTurned)
}

// forget drops the call that deletes what the test has deleted, or has given another name.
func (a *account) forget(name string) {
	a.made = slices.DeleteFunc(a.made, func(call []string) bool { return slices.Contains(call, name) })
}
