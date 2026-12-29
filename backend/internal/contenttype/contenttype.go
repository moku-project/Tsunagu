// Package contenttype names the kinds of media the server handles, as stored in media.content_type.
package contenttype

const (
	Manga = "manga"
	Anime = "anime"
	Novel = "novel"
)

var All = []string{Manga, Anime, Novel}

// Dirs are the folders each type lives under in downloads and the local source; Moku's localImport.ts uses the same names.
var Dirs = map[string]string{Manga: "manga", Anime: "anime", Novel: "novels"}
