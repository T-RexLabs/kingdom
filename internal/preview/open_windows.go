package preview

import "os"

// openRegular opens name in root for reading only if it is a regular file.
// Windows has no FIFOs in a folder; named pipes live in their own namespace.
func openRegular(root *os.Root, name string) (*os.File, error) {
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	return regularOnly(file, name)
}
