package fakeclaude

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"nestbox/internal/proc"
)

// authLogin imitates `claude auth login` as renewal runs it: on a terminal,
// it prints the login URL and a prompt, reads the code and says whether the
// login succeeded. Without a terminal it refuses, so a test sees that nestbox
// gave it one.
func authLogin(c Control) {
	if !proc.IsTerminal(os.Stdin.Fd()) || !proc.IsTerminal(os.Stdout.Fd()) {
		fmt.Fprintln(os.Stderr, "Error: auth login needs a terminal")
		os.Exit(1)
	}
	if c.Login.ExitBeforeURL {
		fmt.Println("Error: cannot reach the login service")
		os.Exit(1)
	}
	fmt.Println("Opening the browser to sign in…")
	if c.Login.NoURL {
		waitForever()
	}
	fmt.Println("Browser didn't open? Use the url below to sign in:")
	// A hyperlink escape around the URL, as terminal programs print them.
	fmt.Printf("\x1b]8;;%s\x07%s\x1b]8;;\x07\n", c.Login.URL, c.Login.URL)
	fmt.Print("Paste code here if prompted > ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if c.Login.HangAfterCode {
		waitForever()
	}
	if strings.TrimSpace(line) != c.Login.Code {
		for i := 0; i < c.Login.FailLines; i++ {
			fmt.Printf("error detail %d\n", i+1)
		}
		fmt.Println("Login failed")
		os.Exit(1)
	}
	fmt.Println("Login successful.")
}
