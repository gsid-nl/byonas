package spotlight

import (
	"path/filepath"
	"strings"
)

// folderType is the type of a folder: the one Samba asks for when Finder's
// Kind is Folder.
const folderType = "text/directory"

// Samba turns Finder's kinds into these MIME types (its
// elasticsearch_mappings.json), so a file gets the type that Samba asks for,
// which is not always its own: every presentation has the OpenDocument one,
// and archives Samba does not know count as tar.
const (
	plain        = "text/plain"
	presentation = "application/vnd.oasis.opendocument.presentation"
	archive      = "application/x-tar"
	program      = "application/octet-stream"
)

// kinds is the type of a file by its extension. Word processor and
// spreadsheet files have an application/vnd type; nothing else has.
var kinds = map[string]string{
	"pdf": "application/pdf", "eml": "message/rfc822", "vcf": "text/x-vcard",
	"txt": plain, "md": plain, "log": plain, "csv": plain, "srt": plain, "nfo": plain, "ini": plain, "conf": plain, "json": plain, "yaml": plain, "yml": plain,
	"rtf": "text/rtf", "htm": "text/html", "html": "text/html", "xml": "text/xml",

	"doc": "application/vnd.ms-word", "docx": "application/vnd.ms-word", "pages": "application/vnd.apple.pages", "odt": "application/vnd.oasis.opendocument.text",
	"xls": "application/vnd.ms-excel", "xlsx": "application/vnd.ms-excel", "numbers": "application/vnd.apple.numbers", "ods": "application/vnd.oasis.opendocument.spreadsheet",
	"epub": "application/vnd.epub",
	"ppt":  presentation, "pptx": presentation, "key": presentation, "odp": presentation,

	"jpg": "image/jpeg", "jpeg": "image/jpeg", "tif": "image/tiff", "tiff": "image/tiff", "gif": "image/gif", "png": "image/png", "bmp": "image/bmp",
	"heic": "image/heic", "heif": "image/heic", "webp": "image/webp", "avif": "image/avif", "svg": "image/svg", "psd": "image/psd", "ico": "image/ico",
	"dng": "image/raw", "cr2": "image/raw", "cr3": "image/raw", "nef": "image/raw", "arw": "image/raw", "orf": "image/raw", "raf": "image/raw", "rw2": "image/raw",

	"mp4": "video/mp4", "m4v": "video/mp4", "mov": "video/quicktime", "mkv": "video/matroska", "avi": "video/avi", "webm": "video/webm", "wmv": "video/wmv",
	"mpg": "video/mpeg", "mpeg": "video/mpeg", "ts": "video/mpeg", "m2ts": "video/mpeg", "vob": "video/mpeg", "flv": "video/flv", "3gp": "video/3gpp",

	"mp3": "audio/mpeg", "m4a": "audio/x-aac", "aac": "audio/x-aac", "m4b": "audio/x-aac", "flac": "audio/flac", "wav": "audio/wav", "ogg": "audio/ogg",
	"opus": "audio/ogg", "aif": "audio/aiff", "aiff": "audio/aiff", "wma": "audio/wma",

	"zip": "application/zip", "bz": "application/x-bzip", "bz2": "application/x-bzip2", "7z": "application/x-7z-compressed",
	"tar": archive, "gz": archive, "tgz": archive, "xz": archive, "zst": archive, "rar": archive,

	"app": program, "exe": program, "msi": program, "dmg": program, "pkg": program, "deb": program, "apk": program, "iso": program,
}

// kind is the type of a file by its name; empty when its extension says
// nothing.
func kind(name string) string {
	return kinds[strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))]
}

// packages are folders a Mac shows as one file: the search finds the folder
// and does not look inside. A Time Machine backup is one, with tens of
// thousands of files in it.
var packages = map[string]bool{
	".sparsebundle": true, ".backupbundle": true, ".photoslibrary": true, ".musiclibrary": true, ".tvlibrary": true, ".fcpbundle": true, ".logicx": true, ".app": true,
}

func isPackage(name string) bool { return packages[strings.ToLower(filepath.Ext(name))] }
