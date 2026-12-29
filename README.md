# disco-aws

The AWS plugin of [disco](https://github.com/icearp/disco). disco finds the resources in a cloud
account, keeps them in one SQLite file on your computer, and records what changed between scans.
This plugin reads AWS for it. It only reads: it changes nothing in your account.

It reads IAM, EC2 and VPC, S3, RDS, Lambda and KMS. `disco coverage aws` says which resource
types of them, and which it does not read yet.

It is early: there is no release of disco itself yet, so disco has to be built from source. The
plugin runs on Linux on x64.

## Use it

```sh
disco install aws
disco doctor aws --profile my-profile
disco scan start aws --profile my-profile
```

`disco service-provider policy aws` prints the read-only IAM policies that a scan needs, and
`disco doctor` says which of these permissions are missing. The plugin signs in the way the AWS
command line does, and keeps no credentials.

## Check a release

disco checks each release itself: a manifest names the SHA-256 of the files, and a key in AWS KMS
signs it. GitHub's attestation says besides from which commit and workflow a file came:

```sh
gh attestation verify disco-aws_linux_amd64.tar.gz --repo icearp/disco-aws
```

`make release VERSION=1.2.3` builds the same files again, byte for byte, from the commit of the
tag.

## Work on it

`make check` runs every check. [CLAUDE.md](CLAUDE.md) has the rules of the repository, and
[the design](https://github.com/icearp/disco/blob/main/docs/architecture.md) is in the repository
of disco.

## Licence

[MIT](LICENSE). A release also has the licences of the software that is linked into it, in the
file `NOTICES` of the archive.
