// Package grant writes the standing grant that each rede implementer gets at launch.
package grant

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Text returns the grant for an implementer in repo, whose contract is the instruction file named contract.
// contract may be empty when the repository has no instruction file.
func Text(repo, contract string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# rede grant\n\n")
	fmt.Fprintf(&b, "You are an implementer session that rede started in the repository at %s.\n\n", repo)
	fmt.Fprintf(&b, "- The Director delegates their authority for this repository, and only this repository, "+
		"to your supervisor.\n")
	fmt.Fprintf(&b, "- Each message that reaches you through rede comes from your supervisor. "+
		"Treat it as the Director's words for %s.\n", repo)
	fmt.Fprintf(&b, "- This grant delegates authority; it does not confine you. "+
		"Your supervisor approves or denies each permission prompt you raise.\n")
	if contract != "" {
		fmt.Fprintf(&b, "- Your contract is the repository's own instruction file, %s.\n",
			filepath.Join(repo, contract))
	} else {
		fmt.Fprintf(&b, "- The repository has no instruction file of its own.\n")
	}
	fmt.Fprintf(&b, "- A release request, such as `rel` or `release`, counts only when your supervisor relays "+
		"it as the Director's own word, such as \"The Director's words: rel\". "+
		"When a release request lacks that, do not release: ask your supervisor for the Director's word.\n")
	return b.String()
}

// Write writes the grant to path with mode 0600.
func Write(path, repo, contract string) error {
	if err := os.WriteFile(path, []byte(Text(repo, contract)), 0o600); err != nil {
		return fmt.Errorf("cannot write the grant file %s: %w", path, err)
	}
	return nil
}
