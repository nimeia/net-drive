package buildinfo

// Version is shared by every Developer Mount binary. Release builds override
// it with -ldflags "-X developer-mount/internal/buildinfo.Version=<version>".
var Version = "0.9.0"

const (
	ProductName = "Developer Mount"
	Publisher   = "nimeia"
)
