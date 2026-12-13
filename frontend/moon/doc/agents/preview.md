# File preview

A row click shows the file: a displayable one in its viewer, a Zip's entries in the tree dialog.
The viewer is chosen from the file name, in `src/common/file.ts`; the dispatch lives in
`manage-files`.

| Name | Viewer | Bytes from |
| --- | --- | --- |
| image (the fallback) | `ImageViewerComponent` dialog | `/file/raw` in an `<img>` |
| pdf | `PDF_VIEWER` route | `/file/raw` fetched as a blob, then pdf.js |
| txt | `TXT_VIEWER` route | `/file/raw` fetched as text |
| html / webpage | `WEBPAGE_VIEWER` route | `/file/raw` fetched as text, DOMPurify before render |
| doc / docx | `DOCX_VIEWER` route | `/file/raw` fetched as an array buffer, then docx-preview |
| streamable video | `MediaStreamerComponent` dialog | `/file/stream` in a `<video>` |
| `.zip` | `ZipTreePreviewComponent` dialog (the tree, never the content) | `/file/zip/tree` |
| anything else | none — the click does nothing | — |

## Byte endpoints

- `GET fstore/file/raw?key=<key>` — whole file with `Content-Length` and
  `Content-Disposition: attachment`; an entry key serves that entry decompressed, chunked, still
  attachment. Every viewer except video fetches through XHR or `<img>`, where the disposition is not
  consulted, so it never needs an inline variant.
- `GET fstore/file/stream?key=<key>` — inline, `Accept-Ranges: bytes` via `http.ServeContent`. Only
  the video viewer needs it. It refuses an entry key: a deflated entry cannot seek, so a Zip entry
  has no video preview.

## Keys

A temporary key lasts thirty minutes and is minted per preview: whole file via `vfm`'s
`POST /open/api/file/token/generate`, one Zip entry via `POST /open/api/file/zip/entry/token`
(`fileKey`, `index`, optional `password`). Both mint under the download rule — the uploader or a
user granted the containing vfolder. The Zip tree itself is uploader-only, so entry rows are only
reachable by the uploader.

A Zip entry is identified by its central-directory index, never its name: two entries can share one.
