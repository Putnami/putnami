package store

// hashExtraFiles is extraFilesDigest for inputs a test knows to be readable.
func hashExtraFiles(workspaceRoot string, paths []string) string {
	digest, _, err := extraFilesDigest(workspaceRoot, paths)
	if err != nil {
		panic(err)
	}
	return digest
}

// mustLookupExtraFiles is cm.lookupExtraFilesHash for inputs a test knows to
// be readable.
func mustLookupExtraFiles(cm *CacheManager, workspaceRoot string, paths []string) string {
	digest, err := cm.lookupExtraFilesHash(workspaceRoot, paths)
	if err != nil {
		panic(err)
	}
	return digest
}
