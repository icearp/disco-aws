package aws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/engine"
)

// signIn gives the credentials of another provider, and marks each error of it as a
// [signInError]. The SDK gives the same kinds of error for a refused call and for credentials
// that it could not renew, and only the first is about a resource.
type signIn struct{ from sdk.CredentialsProvider }

// Retrieve returns the credentials. Where the caller gave up, that is the error, and no fault
// of the sign-in.
func (s signIn) Retrieve(ctx context.Context) (sdk.Credentials, error) {
	credentials, err := s.from.Retrieve(ctx)
	if err != nil && ctx.Err() != nil {
		return sdk.Credentials{}, &smithy.CanceledError{Err: ctx.Err()}
	}
	if err != nil {
		return sdk.Credentials{}, signInError{err}
	}
	return credentials, nil
}

// signInError is an error of getting credentials.
type signInError struct{ cause error }

func (e signInError) Error() string { return "get credentials: " + e.cause.Error() }

func (e signInError) Unwrap() error { return e.cause }

// classify returns what an error of a scan's call means, and the error of the contract that it
// is. What AWS does not find is taken as gone, though it can also be a setting that the
// resource does not have: the engine tells the two apart by whether a later read of the resource
// is answered. For a list call under a parent, both mean that the parent has no children. An
// error that classify does not know ends the scan unit.
func classify(_ string, err error) (engine.Outcome, error) {
	known, code := inSession(err), codeOf(err)
	_, atSignIn := errors.AsType[signInError](err)
	switch {
	case atSignIn:
		return engine.Fatal, known
	case errors.Is(known, plugin.ErrAccessDenied):
		return engine.Denied, known
	case errors.Is(known, plugin.ErrUnavailable):
		return engine.Fatal, known
	case strings.Contains(code, "NoSuch"), strings.Contains(code, "NotFound"):
		return engine.Gone, known
	case errors.Is(known, plugin.ErrUnsupported), statusOf(err) == http.StatusMethodNotAllowed && code != "MethodNotAllowed":
		// The code can be about an input or about the resource. A read sends only what its plan
		// takes for this resource, so either way the call is not for a resource of this kind. A
		// KMS key in a custom key store, for one, has no rotation status. Where the Region lacks
		// the operation, the resource has no such value there. HTTP has the status 405
		// for the same: S3 gives it for an operation that has a second version. It gives it also
		// to an identity of another account, for any operation, with the code MethodNotAllowed.
		// That says nothing about the resource.
		return engine.NotConfigured, known
	default:
		return engine.Fatal, known
	}
}

// inSession returns the error of a call after the sign-in as the error of the contract that it
// is. A session that was signed in and may not renew its credentials has ended.
func inSession(err error) error {
	known := contractError(err)
	if _, atSignIn := errors.AsType[signInError](err); atSignIn && errors.Is(known, plugin.ErrAccessDenied) {
		return fmt.Errorf("%w: %w", plugin.ErrCredentialsExpired, err)
	}
	return known
}

// contractError returns an error of the SDK as the error of the contract that it is, or as it
// is where the contract has none for it.
func contractError(err error) error {
	is := kindOf(err)
	if is == nil {
		return err
	}
	return fmt.Errorf("%w: %w", is, err)
}

// kindOf returns the error of the contract that an error of the SDK is, or nil.
func kindOf(err error) error {
	code := codeOf(err)
	_, throttled := retry.DefaultThrottleErrorCodes[code]
	_, atSignIn := errors.AsType[signInError](err)
	_, gaveUp := errors.AsType[*smithy.CanceledError](err)
	switch {
	case gaveUp, errors.Is(err, context.Canceled):
		// The SDK has the first also for a deadline of the caller that passed. A time-out of the
		// network is none of the two.
		return nil
	case code == "AccessDenied", code == "AccessDeniedException", atSignIn && code == "ForbiddenException":
		// IAM Identity Center has the last one for a role that the user may not take.
		return plugin.ErrAccessDenied
	case statusOf(err) == http.StatusForbidden && code == "UnknownError":
		// The SDK has this code where the answer names none. S3 Control answers so to
		// ListStorageLensConfigurations in ap-northeast-3. Measured on December 26, 2026.
		return plugin.ErrAccessDenied
	case code == "ExpiredToken", code == "ExpiredTokenException":
		return plugin.ErrCredentialsExpired
	case throttled:
		return plugin.ErrThrottled
	case strings.HasPrefix(code, "UnsupportedOperation"), code == "InvalidAction":
		// EC2 gives both for a list call in a Region that lacks what the call lists. Measured on
		// December 26, 2026 in the 17 Regions of one account: UnsupportedOperation for carrier
		// gateways, for one, and InvalidAction for Verified Access.
		return plugin.ErrUnsupported
	case unavailable(err):
		return plugin.ErrUnavailable
	case atSignIn:
		// What is left gave no credentials: a saved sign-in that is missing or too old, one that
		// AWS no longer takes, no credentials at all, or a failed command that gives them. The SDK
		// has only words for most of these. This error of the contract is the one that has the
		// user sign in again; the cause goes to the log.
		return plugin.ErrCredentialsExpired
	default:
		return nil
	}
}

// codeOf returns the code that AWS gave an error, or empty text where AWS did not answer.
func codeOf(err error) string {
	if answered, is := errors.AsType[smithy.APIError](err); is {
		return answered.ErrorCode()
	}
	return ""
}

// unavailable reports whether AWS could not be reached, stopped answering or had a fault of its own.
func unavailable(err error) bool {
	_, notSent := errors.AsType[*smithyhttp.RequestSendError](err)
	_, silent := errors.AsType[*awshttp.ResponseTimeoutError](err)
	// A connection that breaks in the middle of an answer gives one of these two, by whether it was
	// closed or reset. The SDK passes both on as they are.
	isCut := errors.Is(err, io.ErrUnexpectedEOF)
	_, isReset := errors.AsType[*net.OpError](err)
	return notSent || silent || isCut || isReset || statusOf(err) >= http.StatusInternalServerError
}

// statusOf returns the HTTP status that AWS answered an error with, or zero without an answer.
func statusOf(err error) int {
	if answered, is := errors.AsType[*awshttp.ResponseError](err); is {
		return answered.HTTPStatusCode()
	}
	return 0
}
