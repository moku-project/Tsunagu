package localsource

import "strings"

const zipPrefix = "zip://"

func ZipPagePath(archivePath, entryName string) string {
	return zipPrefix + archivePath + "!" + entryName
}

func ParseZipPagePath(p string) (archivePath, entryName string, ok bool) {
	rest, found := strings.CutPrefix(p, zipPrefix)
	if !found {
		return "", "", false
	}
	i := strings.LastIndex(rest, "!")
	if i < 0 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

const docxPrefix = "docx://"

func DocxBookPath(docxPath string) string {
	return docxPrefix + docxPath
}

func ParseDocxBookPath(p string) (docxPath string, ok bool) {
	rest, found := strings.CutPrefix(p, docxPrefix)
	return rest, found
}
