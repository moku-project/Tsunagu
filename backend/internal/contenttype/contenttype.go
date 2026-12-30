// Package contenttype names the media kinds stored in media.content_type.
package contenttype

const (
	Manga = "manga"
	Anime = "anime"
	Novel = "novel"
)

var All = []string{Manga, Anime, Novel}

// Dirs are each type's folder in downloads and the local source; Moku's localImport.ts matches.
var Dirs = map[string]string{Manga: "manga", Anime: "anime", Novel: "novels"}
