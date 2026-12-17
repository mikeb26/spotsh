/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

import (
	"context"
	"crypto"
	"fmt"
	"os"
	"os/user"
	"path/filepath"

	"golang.org/x/crypto/ssh"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

func GetDefaultKeyName(awsCfg aws.Config) string {
	host, err := os.Hostname()
	if err != nil {
		host = "localhost"
	}

	username := "spotsh"
	user, err := user.Current()
	if err == nil {
		username = user.Username
	}

	return fmt.Sprintf("%v@%v.%v", username, host, awsCfg.Region)
}

func getSshRootDir() (string, error) {
	homedir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(homedir, ".ssh"), nil
}

func CreateDefaultKeyPair(ctx context.Context, awsCfg aws.Config,
	ec2Client *ec2.Client) error {

	sshRootDir, err := getSshRootDir()
	if err != nil {
		return err
	}
	err = os.MkdirAll(sshRootDir, 0700)
	if err != nil {
		return err
	}

	keyName := GetDefaultKeyName(awsCfg)
	dryRun := false
	createKeyInput := &ec2.CreateKeyPairInput{
		KeyName:   &keyName,
		DryRun:    &dryRun,
		KeyFormat: types.KeyFormatPem,
		KeyType:   types.KeyTypeEd25519,
	}
	createKeyOutput, err := ec2Client.CreateKeyPair(ctx, createKeyInput)
	if err != nil {
		return err
	}
	localKeyFile := filepath.Join(sshRootDir, keyName)
	err = os.WriteFile(localKeyFile, []byte(*createKeyOutput.KeyMaterial),
		0400)
	if err != nil {
		return err
	}

	return nil
}

func defaultKeyFile(awsCfg aws.Config) (string, error) {
	sshRootDir, err := getSshRootDir()
	if err != nil {
		return "", err
	}
	keyName := GetDefaultKeyName(awsCfg)

	return filepath.Join(sshRootDir, keyName), nil
}

func HaveDefaultKeyPair(awsCfg aws.Config) (bool, error) {
	localKeyFile, err := defaultKeyFile(awsCfg)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(localKeyFile)
	if os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	} // else

	return true, err
}

type LookupKeyItem struct {
	Name         string
	LocalKeyFile string
}

type LookupKeysResult struct {
	Keys map[string]*LookupKeyItem
}

// LookupKeysWithContext lists regional EC2 keys and matching local files.
func LookupKeysWithContext(ctx context.Context, awsCfg aws.Config) (LookupKeysResult, error) {
	lookupKeysResult := LookupKeysResult{
		Keys: make(map[string]*LookupKeyItem),
	}

	ec2Client := ec2.NewFromConfig(awsCfg)
	dryRun := false
	includePublic := true
	descKeyInput := &ec2.DescribeKeyPairsInput{
		DryRun:           &dryRun,
		IncludePublicKey: &includePublic,
	}

	descKeyOutput, err := ec2Client.DescribeKeyPairs(ctx, descKeyInput)
	if err != nil {
		return lookupKeysResult, err
	}
	for _, keypair := range descKeyOutput.KeyPairs {
		if err := ctx.Err(); err != nil {
			return lookupKeysResult, err
		}
		lookupKeysResult.Keys[aws.ToString(keypair.KeyPairId)] = &LookupKeyItem{
			Name:         aws.ToString(keypair.KeyName),
			LocalKeyFile: findMatchingKeyFile(aws.ToString(keypair.PublicKey)),
		}
	}

	return lookupKeysResult, nil
}

// Local keys are optional. Skip unreadable files and keys we cannot use.
func findMatchingKeyFile(authorizedKey string) string {
	pubKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(authorizedKey))
	if err != nil {
		return ""
	}
	key, ok := pubKey.(ssh.CryptoPublicKey)
	if !ok {
		return ""
	}

	sshRootDir, err := getSshRootDir()
	if err != nil {
		return ""
	}
	entries, err := os.ReadDir(sshRootDir)
	if err != nil {
		return ""
	}

	want := key.CryptoPublicKey()
	for _, entry := range entries {
		keyFile := filepath.Join(sshRootDir, entry.Name())
		if isKeypair(keyFile, want) {
			return keyFile
		}
	}

	return ""
}

func isKeypair(keyFile string, want crypto.PublicKey) bool {
	type privateKey interface {
		Public() crypto.PublicKey
	}
	type publicKey interface {
		Equal(crypto.PublicKey) bool
	}

	data, err := os.ReadFile(keyFile)
	if err != nil {
		return false
	}
	raw, err := ssh.ParseRawPrivateKey(data)
	if err != nil {
		return false
	}
	key, ok := raw.(privateKey)
	if !ok {
		return false
	}
	pub, ok := key.Public().(publicKey)
	return ok && pub.Equal(want)
}
