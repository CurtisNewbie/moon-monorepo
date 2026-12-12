import { HttpClient, HttpEvent, HttpHeaders } from "@angular/common/http";
import { Injectable } from "@angular/core";
import { Observable } from "rxjs";
import { environment } from "src/environments/environment";
import { UploadFileParam } from "src/common/file-info";
import { Resp } from "src/common/resp";
import { ZipTreePreview } from "src/common/zip-tree";
import { MatSnackBar } from "@angular/material/snack-bar";

export enum TokenType {
  DOWNLOAD = "DOWNLOAD",
  STREAMING = "STREAMING",
}

@Injectable({
  providedIn: "root",
})
export class FileInfoService {
  constructor(private http: HttpClient, private snackBar: MatSnackBar) {}

  public uploadToMiniFstore(
    uploadParam: UploadFileParam
  ): Observable<HttpEvent<any>> {
    let headers = new HttpHeaders().append(
      "fileName",
      encodeURI(uploadParam.fileName)
    );

    return this.http.put<HttpEvent<any>>("fstore/file", uploadParam.files[0], {
      observe: "events",
      reportProgress: true,
      withCredentials: true,
      headers: headers,
    });
  }

  public generateFileTempToken(
    fileKey: string,
    tokenType: TokenType = TokenType.DOWNLOAD
  ): Observable<Resp<string>> {
    return this.http.post<Resp<string>>(`vfm/open/api/file/token/generate`, {
      fileKey: fileKey,
      tokenType: tokenType,
    });
  }

  /**
   * Read the folder and file structure inside a Zip file, without extracting
   * anything. Only the file's uploader is served.
   */
  public fetchZipTree(fileKey: string): Observable<Resp<ZipTreePreview>> {
    return this.http.get<Resp<ZipTreePreview>>(
      `vfm/open/api/file/zip/tree?fileKey=${encodeURIComponent(fileKey)}`
    );
  }

  /**
   * Mint a temporary key for one entry of a Zip file, addressed by its
   * central-directory index. The key downloads exactly that entry.
   *
   * `password` is the archive's password and only an encrypted entry needs it;
   * it rides in the POST body, never in a URL, and an empty one is left out so
   * the server reports the entry as password-required.
   */
  public mintZipEntryToken(
    fileKey: string,
    index: number,
    password?: string
  ): Observable<Resp<string>> {
    const body: { fileKey: string; index: number; password?: string } = {
      fileKey,
      index,
    };
    if (password) {
      body.password = password;
    }
    return this.http.post<Resp<string>>(`vfm/open/api/file/zip/entry/token`, body);
  }

  public jumpToDownloadUrl(fileKey: string): void {
    this.generateFileTempToken(fileKey).subscribe({
      next: (resp) => {
        if (resp.error) {
          this.snackBar.open(resp.msg, "ok", { duration: 6000 });
          return;
        }
        const token = resp.data;
        const url = "fstore/file/raw?key=" + encodeURIComponent(token);
        window.open(url, "_parent");
      },
    });
  }

  public jumpToZipDownloadUrl(bundleKey: string): void {
    const url = "fstore/file/bundle?key=" + encodeURIComponent(bundleKey);
    window.open(url, "_parent");
  }
}
