// Port of DSH packages/util/native-command/src/index.ts.
//
// Host-native command execution and path-opening utilities. DSH's index only
// re-exports; the Go package exports the same surface directly:
//
//   - runner.go: RunNativeCommand, NativeCommandRunner, CommandError
//   - host_environment.go: IsWsl, HostEnvironmentFacts
//   - path_opener.go: CanOpenNativePath, NativeFileManagerOf, RevealNativePath,
//     OpenNativePath, OpenNativeAssociatedPath, OpenNativeTextFile,
//     NativeFileManager, PathOpenerInternals, PathOpenerRunner
//   - file_applications.go: NativeFileApplications, OpenNativeFileApplication
//   - types.go: NativeFileApplication
//   - desktop_entry.go: DesktopEntryFields, DesktopDataDirectories,
//     DesktopApplicationIcon

package nativecommand
