//go:build !android && !ios

package desktop

import "slices"

// BackgroundArgument starts the app in the tray, without a window. The system
// passes it when the app starts together with the session of the user.
const BackgroundArgument = "-background"

// InBackground reports whether the arguments of the program ask for that.
func InBackground(args []string) bool { return slices.Contains(args, BackgroundArgument) }
