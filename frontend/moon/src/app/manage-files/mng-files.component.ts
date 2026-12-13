import { Location } from "@angular/common";
import { HttpClient, HttpEventType } from "@angular/common/http";
import {
  Component,
  DoCheck,
  ElementRef,
  HostListener,
  OnDestroy,
  OnInit,
  ViewChild,
} from "@angular/core";
import { MatDialog, MatDialogRef } from "@angular/material/dialog";
import { MatMenuTrigger } from "@angular/material/menu";

import {
  emptyUploadFileParam,
  FileInfo,
  FileType,
  SearchFileInfoParam,
  UploadFileParam,
  getFileTypeOpts,
} from "src/common/file-info";
import { ConfirmDialogComponent } from "../dialog/confirm/confirm-dialog.component";
import { animateElementExpanding, isIdEqual } from "../../animate/animate-util";
import { FileInfoService, TokenType } from "../file-info.service";
import { NavigationService } from "../navigation.service";
import { environment } from "src/environments/environment";
import { ActivatedRoute } from "@angular/router";
import { ImageViewerComponent } from "../image-viewer/image-viewer.component";
import {
  isImageByName,
  isPdf,
  isStreamableVideo,
  isTxt,
  resolveSize,
  isWebpage,
  guessFileIconClz,
  isDocx,
} from "src/common/file";
import { MediaStreamerComponent } from "../media-streamer/media-streamer.component";
import { Option } from "src/common/select-util";
import { isEnterKey } from "src/common/condition";
import { dialogSize } from "src/common/dialog-size";
import { NavType } from "../routes";
import { ShareFileQrcodeDialogComponent } from "../share-file-qrcode-dialog/share-file-qrcode-dialog.component";
import { Subscription } from "rxjs";
import { CdkDragDrop, CdkDragMove, moveItemInArray } from "@angular/cdk/drag-drop";
import { MatSnackBar } from "@angular/material/snack-bar";
import { BrowseHistoryRecorder } from "src/common/browse-history";
import { DirTreeNavComponent } from "../dir-tree-nav/dir-tree-nav.component";
import { ZipTreePreviewComponent } from "../zip-tree-preview/zip-tree-preview.component";
import { copyToClipboard } from "src/common/clipboard";
import { Env } from "src/common/env-util";
import { FileBookmark } from "src/common/file-bookmark";
import { FileTrayComponent } from "../file-tray/file-tray.component";
import { ControlledPaginatorComponent } from "../controlled-paginator/controlled-paginator.component";
import { Paging } from "src/common/paging";
import { I18n } from "../i18n.service";
import { Resp } from "src/common/resp";

export interface FetchDirTreeReq {
  fileKey?: string;
}

export interface DirBottomUpTreeNode {
  fileKey?: string;
  name?: string;
  child?: DirBottomUpTreeNode;
}

@Component({
  selector: "app-mng-files",
  templateUrl: "./mng-files.component.html",
  styleUrls: ["./mng-files.component.css"],
  animations: [animateElementExpanding()],
})
export class MngFilesComponent implements OnInit, OnDestroy, DoCheck {
  /** browser-local key for the folder preview choice, namespaced to this page */
  private static readonly FOLDER_PREVIEW_STORAGE_KEY = 'manage-files.folderPreview';

  private readonly compactColumns = ["thumbnail", "name"];
  private readonly wideColumns = [
    "thumbnail",
    "name",
    "parentFileName",
    "uploadTime",
    "size",
    "operation",
  ];
  private readonly wideFolderColumns = [
    "thumbnail",
    "name",
    "uploader",
    "uploadTime",
    "size",
    "operation",
  ];
  /** whether the layout signal currently selects the wide layout */
  private wideLayout: boolean = true;
  private readonly modeSub = this.env.mobile$.subscribe((mobile) => {
    this.wideLayout = !mobile;
  });

  allFileTypeOpts: Option<FileType>[] = getFileTypeOpts(true);
  guessFileIcon = guessFileIconClz;

  /** expanded fileInfo */
  curr: FileInfo;

  /** list of files fetched */
  fileInfoList: FileInfo[] = [];
  /** searching param */
  searchParam: SearchFileInfoParam = {};
  /** progress string */
  progress: string = null;
  /** currently displayed columns */
  get displayedColumns(): string[] {
    const cols = this.wideLayout
      ? this.inFolderNo
        ? this.wideFolderColumns
        : this.wideColumns
      : this.compactColumns;
    if (this.orderBy === 'custom' && this.wideLayout && !this.inFolderNo) {
      return ['dragHandle', ...cols];
    }
    return cols;
  }

  /** cache for directory thumbnail URLs */
  dirThumbnailCache: Map<string, string> = new Map();

  /** enable thumbnail tooltips */
  enableThumbnailTooltip: boolean = true;

  /** draw a directory's known cover inside its folder glyph */
  folderPreview = false;

  // isImage = (f: FileInfo): boolean => this._isImage(f);
  idEquals = isIdEqual;

  selectExpanded = (row: FileInfo) => {
    this.curr = this.curr != null && row.id == this.curr.id ? null : { ...row };
  };

  isEnterKeyPressed = isEnterKey;
  inSensitiveMode = false;
  orderBy: string = 'time';
  orderByDir: string = 'desc';
  /**
   * sort options offered by the toolbar. Size is always offered: choosing it
   * narrows the listing to files, so no type filter has to be picked first.
   * A stable field keeps change detection from making Material rebuild every
   * MatOption on each tick; trackByOptionValue covers the rest.
   */
  readonly sortOptions: Option<string>[] = [
    { name: "time", value: "time" },
    { name: "name", value: "name" },
    { name: "custom", value: "custom" },
    { name: "size", value: "size" },
  ];

  trackByOptionValue = (_index: number, option: Option<string>): string => option.value;

  isReordering: boolean = false;
  trayOpen: boolean = false;
  dragOverIndex: number = -1;
  draggedRowIndex: number = -1;
  lastDragClientY: number = -1;
  private targetPage: number | null = null;
  private targetFileKey: string | null = null;
  /** directory reading streak — confirmed after 5+ consecutive file views */
  private dirReadingConfirmed: boolean = false;
  /** consecutive file preview count for streak detection */
  private dirPreviewCount: number = 0;
  private prevPreviewedKey: string = '';
  private dirPagePrompted = false;
  private navLock = false;
  private pendingNavDir: boolean | null = null;
  /** whether a directory zip key request is still pending */
  private dirZipRequestInFlight = false;

  @ViewChild(ControlledPaginatorComponent, { static: true })
  pagingController: ControlledPaginatorComponent;

  /*
  -----------------------

  Virtual Folders

  -----------------------
  */

  /** the folderNo of the folder that we are currently in */
  inFolderNo: string = "";
  /** the name of the folder that we are currently in */
  inFolderName: string = "";

  /*
  -----------------------

  Directory

  -----------------------
  */

  /** the name of the directory that we are currently in */
  inDirFileName: string = null;
  /** the file key of the directory that we are currently in */
  inDirFileKey: string = null;
  /** whether the current directory is marked as comic */
  currentDirIsComic: boolean = false;
  /** cache of directory comic status from navigation history */
  dirComicCache: { [fileKey: string]: boolean } = {};

  /** whether we are making directory */
  makingDir: boolean = false;
  /** name of new dir */
  newDirName: string = null;

  /*
  -----------------------

  Uploading

  -----------------------
  */
  /** whther the upload panel is expanded */
  expandUploadPanel = false;
  /** params for uploading */
  uploadParam: UploadFileParam = emptyUploadFileParam();
  /** displayed upload file name */
  displayedUploadName: string = null;
  /** whether we are uploading */
  isUploading: boolean = false;
  /** name of directory that we may upload files into */
  uploadDirName: string = null;
  /** auto complete for dirs that we may upload file into */
  autoCompUploadDirs: string[] = [];
  /** Always points to current file, so the next will be uploadIndex+1 */
  uploadIndex = -1;
  /** subscription of current uploading */
  uploadSub: Subscription = null;
  /** Ignore upload on duplicate name found*/
  ignoreOnDupName: boolean = true;

  /*
  ----------------------------------

  Labels

  ----------------------------------
  */

  @ViewChild("newDirNameInput")
  newDirNameInput: ElementRef;

  @ViewChild("uploadFileInput")
  uploadFileInput: ElementRef;

  @ViewChild("searchFilenameInput")
  searchFilenameInput: ElementRef;

  @ViewChild("tableWrapper")
  tableWrapper: ElementRef;

  /** hidden anchor carrying the row menu; it opens where the pointer is */
  @ViewChild("rowMenuAnchor", { static: true })
  rowMenuAnchor: ElementRef;
  @ViewChild(MatMenuTrigger, { static: true })
  rowMenuTrigger: MatMenuTrigger;
  /** viewport position of the hidden menu anchor */
  rowMenuPosition = { x: "0", y: "0" };
  /** the row the menu that is open acts on */
  menuRow: FileInfo = null;
  /** pending long-press timer, cleared when the press is cancelled */
  private longPressTimer: any = null;
  private longPressStart = { x: 0, y: 0 };
  /** swallows the click that follows a long press, so the row does not also open */
  private suppressRowClick = false;
  private suppressRowClickTimer: any = null;

  setSearchFileType = (fileType) => (this.searchParam.fileType = fileType);

  constructor(
    public i18n: I18n,
    private dialog: MatDialog,
    private fileService: FileInfoService,
    private nav: NavigationService,
    private http: HttpClient,
    private route: ActivatedRoute,
    private location: Location,
    private snackBar: MatSnackBar,
    private browseHistoryRecorder: BrowseHistoryRecorder,
    public fileBookmark: FileBookmark,
    public env: Env
  ) {}

  ngDoCheck(): void {}

  ngOnDestroy(): void {
    this.modeSub.unsubscribe();
    this.dirThumbnailCache.clear();
    this.clearLongPress();
    if (this.suppressRowClickTimer) {
      clearTimeout(this.suppressRowClickTimer);
      this.suppressRowClickTimer = null;
    }
  }

  ngOnInit() {
    // select-all is handled by @HostListener
    // parseRouteParam is deferred to onPaginatorReady() — paginator must init first
    this.folderPreview = this.readFolderPreviewPref();
  }

  /** Persist the folder preview choice for the next visit in this browser. */
  onFolderPreviewChange(): void {
    try {
      localStorage.setItem(
        MngFilesComponent.FOLDER_PREVIEW_STORAGE_KEY,
        this.folderPreview ? '1' : '0'
      );
    } catch (e) {
      // a browser that refuses storage keeps the choice for this visit only
    }
  }

  onPaginatorReady() {
    // defer to next tick to avoid ExpressionChangedAfterItHasBeenCheckedError
    // from paramMap.subscribe modifying component state during CD cycle
    setTimeout(() => this.parseRouteParam());
  }

  parseRouteParam() {
    this.route.paramMap.subscribe(async (params) => {
      // vfolder
      this.inFolderNo = params.get("folderNo");
      this.inFolderName = params.get("folderName");

      // searched name
      let searchedFileKey = params.get("searchedFileKey");
      if (searchedFileKey) {
        this.searchParam.fileKey = searchedFileKey;
      }

      let ob = params.get("orderBy");
      if (ob) {
        this.orderBy = ob;
        // a size sort ranks files only, so a deep link into one opens on File
        // instead of showing All while the sort control is blank
        if (ob === 'size') {
          this.searchParam.fileType = FileType.FILE;
        }
        // an explicit orderDir (e.g. resuming a browse-history entry) wins over the default
        const od = params.get("orderDir");
        this.orderByDir = od || (ob === 'name' ? 'asc' : 'desc');
      }

      const targetPageParam = params.get("targetPage");
      if (targetPageParam) {
        this.targetPage = parseInt(targetPageParam, 10);
      }

      const targetFileKeyParam = params.get("targetFileKey");
      if (targetFileKeyParam) {
        this.targetFileKey = targetFileKeyParam;
      }

      const autoPreview = params.get("autoPreview") === "true";

      // reset reading streak when entering a new dir
      this.dirReadingConfirmed = false;
      this.dirPreviewCount = 0;
      this.prevPreviewedKey = '';
      this.dirPagePrompted = false;

      // directory
      this.inDirFileKey = params.get("parentDirKey");
      if (this.inDirFileKey) {
        this.currentDirIsComic = params.get("parentDirComic") === "true";
        this.fetchBottomUpDirTree(this.inDirFileKey);
      } else {
        this.inDirFileName = "";
        this.currentDirIsComic = false;
      }

      // fetch cached orderBy preference from backend for non-comic dirs
      if (!ob && !this.currentDirIsComic && !this.inFolderNo) {
        await this.fetchOrderByPreference();
      }

      // if we are already in a directory, by default we upload to current directory
      if (this.expandUploadPanel && this.inDirFileName) {
        this.uploadDirName = this.inDirFileName;
      }

      if (this.pagingController) {
        if (this.targetFileKey && this.inDirFileKey) {
          const fileKey = this.targetFileKey;
          const parentFile = this.inDirFileKey;
          this.targetFileKey = null;
          this.targetPage = null;
          this.http.post<any>('/vfm/open/api/file/position', {
            fileKey: fileKey,
            parentFile: parentFile,
            limit: this.pagingController.paging.limit,
            orderBy: this.orderBy,
            orderDir: this.orderByDir,
          }).subscribe(resp => {
            const page = resp.data?.page || 1;
            this.pagingController.paging.page = page;
            this.fetchFileInfoList(() => {
              this.pagingController.syncPage(page);
              if (autoPreview) {
                const f = this.fileInfoList.find(fi => fi.uuid === fileKey);
                if (f) {
                  this.preview(f, this.fileInfoList.indexOf(f));
                }
              }
            });
          });
        } else if (this.targetPage && this.targetPage > 0) {
          const tp = this.targetPage;
          this.targetPage = null;
          this.pagingController.paging.page = tp;
          this.fetchFileInfoList(() => {
            this.pagingController.syncPage(tp);
          });
        } else if (this.inDirFileKey && !this.dirPagePrompted && this.orderBy !== 'size') {
          // a size sort records no cursor, so there is never one to resume
          this.dirPagePrompted = true;
          this.browseHistoryRecorder.getDirPage(this.inDirFileKey, this.orderBy, this.orderByDir).subscribe(fileKey => {
            // dialog prompt
            if (fileKey) {
              this.http.post<any>('/vfm/open/api/file/position', {
                fileKey: fileKey,
                parentFile: this.inDirFileKey,
                limit: this.pagingController.paging.limit,
                orderBy: this.orderBy,
                orderDir: this.orderByDir,
              }).subscribe(posResp => {
                const savedPage = posResp.data?.page || 1;
                if (savedPage > 1) {
                  this.dialog.open(ConfirmDialogComponent, {
                    ...dialogSize(500),
                    data: {
                      title: this.i18n.trl("manage-files", "continueReadingTitle"),
                      msg: [this.i18n.trl("manage-files", "continueReadingMsg", "page", String(savedPage))],
                      isNoBtnDisplayed: true,
                    },
                  }).afterClosed().subscribe(confirm => {
                    if (confirm) {
                      this.pagingController.paging.page = savedPage;
                      this.fetchFileInfoList(() => {
                        this.pagingController.syncPage(savedPage);
                        const f = this.fileInfoList.find(fi => fi.uuid === fileKey);
                        if (f) {
                          this.preview(f, this.fileInfoList.indexOf(f));
                        }
                      });
                    } else {
                      this.resetToFirstPage();
                    }
                  });
                } else {
                  this.resetToFirstPage();
                }
              });
            } else {
              this.resetToFirstPage();
            }
          });
        } else if (!this.pagingController.atFirstPage()) {
          this.pagingController.firstPage();
        } else {
          this.fetchFileInfoList();
        }
      }
    });
  }

  /**
   * The folder preview choice this browser stored, off when nothing usable is
   * stored or the browser refuses storage.
   */
  private readFolderPreviewPref(): boolean {
    try {
      return localStorage.getItem(MngFilesComponent.FOLDER_PREVIEW_STORAGE_KEY) === '1';
    } catch (e) {
      return false;
    }
  }

  private resetToFirstPage() {
    if (!this.pagingController.atFirstPage()) {
      this.pagingController.firstPage();
    } else {
      this.fetchFileInfoList();
    }
  }

  @HostListener("document:keydown", ["$event"])
  onSelectAll(evt: KeyboardEvent) {
    if (evt.key !== "a" || !(evt.metaKey || evt.ctrlKey)) {
      return;
    }
    // Don't interfere in virtual folder view
    if (this.inFolderNo) {
      return;
    }
    // Don't interfere with text inputs and textareas
    const tag = (evt.target as HTMLElement)?.tagName?.toLowerCase();
    if (tag === "input" || tag === "textarea") {
      return;
    }
    evt.preventDefault();
    const hadBookmarks = !this.fileBookmark.isEmpty();
    const allBookmarked = this.fileInfoList.every((f) => this.fileBookmark.has(f.uuid));
    for (const f of this.fileInfoList) {
      if (allBookmarked) {
        this.fileBookmark.del(f.uuid);
      } else if (!this.fileBookmark.has(f.uuid)) {
        this.fileBookmark.add({
          fileType: f.fileType,
          thumbnailUrl: f.thumbnailUrl,
          fileKey: f.uuid,
          name: f.name,
          parentFile: this.inDirFileKey,
        });
      }
    }
    this.closeTrayIfBookmarkEmpty(hadBookmarks);
  }

  // make dir
  mkdir() {
    const dirName = this.newDirName;
    if (!dirName) {
      this.snackBar.open("Please enter new directory name", "ok", {
        duration: 3000,
      });
      return;
    }

    this.newDirName = null;
    this.http
      .post<any>(`vfm/open/api/file/make-dir`, {
        name: dirName,
        parentFile: this.inDirFileKey,
      })
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            this.snackBar.open(resp.msg, "ok", { duration: 6000 });
            return;
          }
          this.fetchFileInfoList();
          this.makingDir = false;
        },
      });
  }

  // Go to dir, i.e., list files under the directory
  goToDir(fileKey: string, isComic: boolean = false) {
    this.expandUploadPanel = false;
    this.makingDir = false;
    this.curr = null;
    this.resetSearchParam(false, false);
    this.nav.navigateTo(NavType.MANAGE_FILES, [
      { parentDirKey: fileKey, parentDirComic: isComic },
    ]);
  }

  goToDirAtPage(fileKey: string, page: number, isComic: boolean = false) {
    this.expandUploadPanel = false;
    this.makingDir = false;
    this.curr = null;
    this.searchParam = {};
    this.targetPage = page;
    this.nav.navigateTo(NavType.MANAGE_FILES, [
      { parentDirKey: fileKey, parentDirComic: isComic },
    ]);
  }

  /** fetch file info list */
  fetchFileInfoList(then = null) {
    this.searchParam.parentFile = this.inDirFileKey;

    this.http
      .post<any>(`vfm/open/api/file/list`, {
        paging: this.pagingController.paging,
        filename: this.searchParam.name,
        folderNo: this.inFolderNo,
        parentFile: this.searchParam.parentFile,
        fileType: this.searchParam.fileType,
        sensitive: this.inSensitiveMode,
        orderBy: this.orderBy,
        orderDir: this.orderByDir,
        fileKey: this.searchParam.fileKey,
      })
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            this.snackBar.open(resp.msg, "ok", { duration: 6000 });
            return;
          }
          this.fileInfoList = [];
          const dirUuids: string[] = [];
          if (resp.data.payload) {
            for (let f of resp.data.payload) {
              f.isFile = f.fileType == FileType.FILE;
              f.isDir = !f.isFile;
              f.fileTypeLabel = f.isFile ? "File" : "Directory";
              f.sizeLabel = resolveSize(f.sizeInBytes);
              f.isDisplayable = this.isDisplayable(f);
              if (f.updateTime) f.updateTime = new Date(f.updateTime);
              if (f.uploadTime) f.uploadTime = new Date(f.uploadTime);
              this.fileInfoList.push(f);

              if (f.thumbnailToken) {
                f.thumbnailUrl =
                  "fstore/file/raw?key=" + encodeURIComponent(f.thumbnailToken);
              }

              // Collect directory UUIDs for batch thumbnail fetching
              if (f.isDir && f.uuid) {
                dirUuids.push(f.uuid);
              }
            }
          }

          // Fetch directory thumbnails in batch for better performance
          if (dirUuids.length > 0) {
            this.fetchDirThumbnailsBatch(dirUuids);
          }

          this.pagingController.onTotalChanged(resp.data.paging);

          if (then) {
            then();
          }
        },
        error: (err) => console.log(err),
      });
  }

  /** Upload file */
  upload(): void {
    if (this.isUploading) {
      this.snackBar.open("Uploading, please wait for a moment", "ok", {
        duration: 3000,
      });
      return;
    }

    if (this.uploadParam.files.length < 1) {
      this.snackBar.open("Please select a file to upload", "ok", {
        duration: 3000,
      });
      return;
    }

    let isSingleUpload = this._isSingleUpload();

    // single file upload name is required
    if (!this.displayedUploadName && isSingleUpload) {
      this.snackBar.open("Please enter filename", "ok", { duration: 3000 });
      return;
    }

    this.uploadParam.ignoreOnDupName = this.ignoreOnDupName;

    if (isSingleUpload) {
      // only need to upload a single file
      this.isUploading = true;
      this.uploadParam.fileName = this.displayedUploadName;
      this._doUpload(this.uploadParam);
    } else {
      // upload one by one
      this.isUploading = true;
      this._doUpload(this._prepNextUpload(), false);
    }
  }

  leaveFolder() {
    if (!this.inFolderNo) return;

    this.nav.navigateTo(NavType.FOLDERS);
  }

  /** Handle events on file selected/changed */
  onFileSelected(files: File[]): void {
    if (this.isUploading) return; // files can't be changed while uploading

    if (files.length < 1) {
      this._resetFileUploadParam();
      return;
    }

    this.uploadParam.files = files;
    this._setDisplayedFileName();

    if (!environment.production) {
      console.log("uploadParam.files", this.uploadParam.files);
    }
  }

  goPrevDir() {
    if (!this.inDirFileKey || !this.inDirFileName) {
      this.inDirFileKey = null;
      this.inDirFileName = null;
      return;
    }

    this.expandUploadPanel = false;
    this.makingDir = false;
    this.http
      .get<any>(`vfm/open/api/file/parent?fileKey=${this.inDirFileKey}`)
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            this.snackBar.open(resp.msg, "ok", { duration: 6000 });
            return;
          }
          if (resp.data) {
            this.goToDir(resp.data.fileKey, this.dirComicCache[resp.data.fileKey] || false);
          } else {
            this.nav.navigateTo(NavType.MANAGE_FILES, []);
          }
        },
      });
  }

  /** Reset all parameters used for searching, and the fetch the list */
  resetSearchParam(
    setFirstPage: boolean = true,
    fetchFileInfoList: boolean = true
  ): void {
    // a size sort is transient, so reset returns to the normal time order
    if (this.orderBy === 'size') {
      this.orderBy = 'time';
      this.orderByDir = 'desc';
    }
    this.curr = null;
    if (
      this.searchParam.fileKey &&
      this.fileInfoList &&
      this.fileInfoList.length > 0
    ) {
      this.http
        .get<any>(
          `vfm/open/api/file/parent?fileKey=${this.searchParam.fileKey}`
        )
        .subscribe({
          next: (resp) => {
            if (resp.error) {
              this.snackBar.open(resp.msg, "ok", { duration: 6000 });
              return;
            }
            if (resp.data) {
              const parentFileKey = resp.data.fileKey;
              const fileKey = this.searchParam.fileKey!;

              // Ask backend which page the file is on under current sort/filter
              const body: any = {
                fileKey: fileKey,
                parentFile: parentFileKey,
                limit: this.pagingController.paging.limit,
                orderBy: this.orderBy,
                orderDir: this.orderByDir,
              };
              if (this.searchParam.fileType) body.fileType = this.searchParam.fileType;

              this.http.post<any>(`vfm/open/api/file/position`, body)
                .subscribe({
                  next: (posResp) => {
                    this.searchParam.fileKey = null;
                    if (posResp.error || !posResp.data) {
                      this.goToDir(parentFileKey); // fallback to page 1
                      return;
                    }
                    this.goToDirAtPage(parentFileKey, posResp.data.page);
                  },
                  error: () => {
                    this.searchParam.fileKey = null;
                    this.goToDir(parentFileKey); // fallback to page 1
                  }
                });
              return;
            }
          }});
      return;
    }

    this.searchParam = {};
    if (setFirstPage && !this.pagingController.atFirstPage()) {
      this.pagingController.firstPage(); // this also triggers fetchFileInfoList
    } else {
      if (fetchFileInfoList) this.fetchFileInfoList();
    }

    let p: any = {};
    if (this.inDirFileKey) {
      p.parentDirKey = this.inDirFileKey;
    }
    if (this.inFolderNo) {
      p.folderNo = this.inFolderNo;
    }
    if (this.inFolderName) {
      p.folderName = this.inFolderName;
    }
    this.nav.navigateTo(NavType.MANAGE_FILES, [p]);
  }

  truncateDir(f: FileInfo): void {
    if (!f) {
      return;
    }

    let msgs = [
      `You sure you want to truncate directory '${f.name}'?`,
      "All files in this directory will be deleted.",
    ];
    this.dialog
      .open(ConfirmDialogComponent, {
        ...dialogSize(500),
        data: {
          title: "Truncate Directory",
          msg: msgs,
          isNoBtnDisplayed: true,
        },
      })
      .afterClosed()
      .subscribe((confirm) => {
        if (!confirm) {
          return;
        }

        this.http
          .post<any>(`vfm/open/api/file/dir/truncate`, {
            uuid: f.uuid,
          })
          .subscribe((resp) => {
            if (resp.error) {
              this.snackBar.open(resp.msg, "ok", { duration: 6000 });
              return;
            }
            this.snackBar.open(
              "Truncating directory, please wait for a while",
              "ok",
              { duration: 3000 }
            );
            this.curr = null;
            this.fetchFileInfoList();
          });
      });
  }

  subSetToStr(set: Set<string>, maxCount: number): string {
    let s: string = "";
    let i: number = 0;
    for (let e of set) {
      if (i++ >= maxCount) break;

      s += e + ", ";
    }
    return s.substring(0, s.length - ", ".length);
  }

  /** Cancel the file uploading */
  cancelFileUpload(): void {
    if (!this.isUploading) return;

    if (this.uploadSub != null && !this.uploadSub.closed) {
      this.uploadSub.unsubscribe();
      return;
    }

    this.isUploading = false;
    this._resetFileUploadParam();
    this.snackBar.open("File uploading cancelled", "ok", { duration: 3000 });
  }

  /** Toggle comic mark on directory */
  toggleComic(u: FileInfo): void {
    if (!u || !u.isDir) return;
    u.isComic = !u.isComic;
    this.update(u);
  }

  /** Update file's info */
  update(u: FileInfo): void {
    if (!u) return;

    const body: any = {
      id: u.id,
      name: u.name,
      sensitiveMode: u.sensitiveMode,
    };
    if (u.isDir) {
      body.isComic = u.isComic;
    }

    this.http
      .post<any>(`vfm/open/api/file/info/update`, body)
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            this.snackBar.open(resp.msg, "ok", { duration: 6000 });
            return;
          }
        },
        complete: () => {
          this.fetchFileInfoList();
          this.curr = null;
        },
      });
  }

  /** Guess whether the file is displayable by its name */
  isDisplayable(f: FileInfo): boolean {
    if (!f || !f.isFile) return false;

    const filename: string = f.name;
    if (!filename) return false;

    return (
      isPdf(filename) ||
      isDocx(filename) ||
      isImageByName(filename) ||
      isStreamableVideo(filename) ||
      isTxt(filename) ||
      isWebpage(filename)
    );
  }

  /** Display the file */
  preview(u: FileInfo, idx: number): void {
    this.browseHistoryRecorder.record(u.uuid);

    // Directory browse history — record after 5+ consecutive file views.
    // A size sort is transient, so it leaves no resumable position behind.
    if (this.inDirFileKey && u.uuid && this.orderBy !== 'size') {
      if (this.prevPreviewedKey && u.uuid === this.prevPreviewedKey) {
        // same file: don't count toward streak. still record if already confirmed.
        if (this.dirReadingConfirmed) {
          this.browseHistoryRecorder.recordDirPage(this.inDirFileKey, u.uuid, this.orderBy, this.orderByDir);
        }
      } else {
        this.prevPreviewedKey = u.uuid;

        if (!this.dirReadingConfirmed) {
          this.dirPreviewCount++;
          // Confirm reading intent after 5+ distinct consecutive file views
          if (this.dirPreviewCount >= 5) {
            this.dirReadingConfirmed = true;
          }
        }

        if (this.dirReadingConfirmed) {
          this.browseHistoryRecorder.recordDirPage(this.inDirFileKey, u.uuid, this.orderBy, this.orderByDir);
        }
      }
    }

    const isStreaming = isStreamableVideo(u.name);
    this.fileService
      .generateFileTempToken(
        u.uuid,
        isStreaming ? TokenType.STREAMING : TokenType.DOWNLOAD
      )
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            this.snackBar.open(resp.msg, "ok", { duration: 6000 });
            this.navLock = false;
            this.pendingNavDir = null;
            return;
          }

          const token = resp.data;
          const getDownloadUrl = () =>
            "fstore/file/raw?key=" + encodeURIComponent(token);
          const getStreamingUrl = () =>
            "fstore/file/stream?key=" + encodeURIComponent(token);

          let closeDialog = (afterClose) => {};
          let nextIdx = -1;
          let fetchNewList = false;
          let fetchNewListNextPage = false;
          let closing = false;
          const canNav = (fn): boolean => {
            return isImageByName(fn) || isStreamableVideo(fn);
          };

          let leftRight = (isLeft) => {
            if (this.navLock) {
              this.pendingNavDir = isLeft;
              return;
            }
            if (!isLeft) {
              if (idx + 1 >= this.fileInfoList.length) {
                if (this.pagingController.nextPage()) {
                  fetchNewList = true;
                  fetchNewListNextPage = true;
                }
              } else {
                for (let j = idx + 1; j < this.fileInfoList.length; j++) {
                  if (canNav(this.fileInfoList[j].name)) {
                    nextIdx = j;
                    break;
                  }
                }
                if (nextIdx == -1 && this.pagingController.nextPage()) {
                  fetchNewList = true;
                  fetchNewListNextPage = true;
                }
              }
            } else if (isLeft) {
              if (idx - 1 < 0) {
                if (this.pagingController.prevPage()) {
                  fetchNewList = true;
                }
              } else {
                for (let j = idx - 1; j > -1; j--) {
                  if (canNav(this.fileInfoList[j].name)) {
                    nextIdx = j;
                    break;
                  }
                }
                if (nextIdx == -1 && this.pagingController.prevPage()) {
                  fetchNewList = true;
                }
              }
            }
            if (!closing && (nextIdx > -1 || fetchNewList)) {
              closing = true;
              this.navLock = true;
              this.pendingNavDir = null;
              closeDialog(() => {
                if (fetchNewList) {
                  this.fetchFileInfoList(() => {
                    let idx = -1;
                    if (fetchNewListNextPage) {
                      for (let j = 0; j < this.fileInfoList.length; j++) {
                        if (canNav(this.fileInfoList[j].name)) {
                          idx = j;
                          break;
                        }
                      }
                    } else {
                      for (let j = this.fileInfoList.length - 1; j > -1; j--) {
                        if (canNav(this.fileInfoList[j].name)) {
                          idx = j;
                          break;
                        }
                      }
                    }
                    if (idx > -1) {
                      this.preview(this.fileInfoList[idx], idx);
                    }
                  });
                } else {
                  this.preview(this.fileInfoList[nextIdx], nextIdx);
                }
              });
            }
          };

          const onOpened = () => {
            this.navLock = false;
            if (this.pendingNavDir !== null) {
              const d = this.pendingNavDir;
              this.pendingNavDir = null;
              leftRight(d);
            }
          };

          if (isStreaming) {
            let d = this.dialog.open(MediaStreamerComponent, {
              data: {
                name: u.name,
                url: getStreamingUrl(),
                token: token,
              },
            });
            closeDialog = (afterClose) => {
              d.afterClosed().subscribe({
                next: () => {
                  afterClose();
                },
              });
              d.close();
            };
            d.componentInstance.prevEventEmitter.subscribe(() => {
              leftRight(true);
            });
            d.componentInstance.nextEventEmitter.subscribe(() => {
              leftRight(false);
            });
            d.afterOpened().subscribe(onOpened);
          } else if (isPdf(u.name)) {
            this.nav.navigateTo(NavType.PDF_VIEWER, [
              { name: u.name, url: getDownloadUrl(), uuid: u.uuid },
            ]);
          } else if (isTxt(u.name)) {
            this.nav.navigateTo(NavType.TXT_VIEWER, [
              { name: u.name, url: getDownloadUrl(), uuid: u.uuid },
            ]);
          } else if (isWebpage(u.name)) {
            this.nav.navigateTo(NavType.WEBPAGE_VIEWER, [
              { name: u.name, url: getDownloadUrl(), uuid: u.uuid },
            ]);
          } else if (isDocx(u.name)) {
            this.nav.navigateTo(NavType.DOCX_VIEWER, [
              { name: u.name, url: getDownloadUrl() },
            ]);
          } else {
            // image
            let dialog = this.dialog.open(ImageViewerComponent, {
              data: {
                name: u.name,
                url: getDownloadUrl(),
                rotate: false,
              },
            });
            closeDialog = (afterClose) => {
              dialog.afterClosed().subscribe({
                next: () => {
                  afterClose();
                },
              });
              dialog.close();
            };

            dialog.componentInstance.swipeLeft.subscribe(() => {
              leftRight(true);
            });

            dialog.componentInstance.swipeRight.subscribe(() => {
              leftRight(false);
            });

            dialog.afterOpened().subscribe(onOpened);

            dialog.keydownEvents().subscribe({
              next: (v: KeyboardEvent) => {
                if (v.code != "ArrowLeft" && v.code != "ArrowRight") {
                  return;
                }
                let isLeft = v.code == "ArrowLeft";
                leftRight(isLeft);
              },
            });
          }
        },
      });
  }

  generateTempTokenQrCode(fi: FileInfo): void {
    if (!fi) return;

    this.fileService.generateFileTempToken(fi.uuid).subscribe({
      next: (resp) => {
        const dialogRef: MatDialogRef<ShareFileQrcodeDialogComponent, boolean> =
          this.dialog.open(ShareFileQrcodeDialogComponent, {
            data: {
              title: "Share File By QRCode",
              msg: ["Scan QRCode to download the file"],
              img:
                window.location.protocol +
                "//" +
                window.location.host +
                "/vfm/open/api/file/token/qrcode?token=" +
                encodeURIComponent(resp.data),
            },
          });

        dialogRef.afterClosed().subscribe((confirm) => {
          // do nothing
        });
      },
    });
  }

  /**
   * Fetch download url and open it in a new tab
   */
  jumpToDownloadUrl(fileKey: string): void {
    this.fileService.jumpToDownloadUrl(fileKey);
  }

  /**
   * Ask vfm for a bundle key, then open the directory archive it points to
   */
  downloadDirAsZip(f: FileInfo): void {
    if (!f || !f.isDir) {
      return;
    }
    // each key lives 30 minutes, so a repeated click only mints a useless one
    if (this.dirZipRequestInFlight) {
      return;
    }

    this.dirZipRequestInFlight = true;
    this.http
      .post<Resp<string>>(`vfm/open/api/file/dir/zip`, { fileKey: f.uuid })
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            this.snackBar.open(resp.msg, "ok", { duration: 6000 });
            return;
          }
          this.curr = null;
          this.fileService.jumpToZipDownloadUrl(resp.data);
        },
        error: (err) => {
          this.dirZipRequestInFlight = false;
          console.log(err);
          this.snackBar.open("Request failed, unknown error", "ok", {
            duration: 3000,
          });
        },
        complete: () => {
          this.dirZipRequestInFlight = false;
        },
      });
  }

  isFileNameInputDisabled(): boolean {
    return this.isUploading || this._isMultipleUpload();
  }

  toggleMkdirPanel() {
    this.makingDir = !this.makingDir;
    if (this.makingDir) {
      this.expandUploadPanel = false;
    }
  }

  toggleUploadPanel() {
    this.expandUploadPanel = !this.expandUploadPanel;

    if (this.expandUploadPanel) {
      this.makingDir = false;

      // if we are already in a directory, by default we upload to current directory
      if (!this.uploadParam.parentFile && this.inDirFileName) {
        this.uploadDirName = this.inDirFileName;
      }
    }
  }

  // -------------------------- private helper methods ------------------------

  private _concatTempFileDownloadUrl(tempToken: string): string {
    return (
      window.location.protocol +
      "//" +
      window.location.host +
      "/fstore/file/raw?key=" +
      encodeURIComponent(tempToken)
    );
  }

  private _setDisplayedFileName(): void {
    if (!this.uploadParam || !this.uploadParam.files) return;

    const files = this.uploadParam.files;
    const firstFile: File = files[0];
    if (this._isSingleUpload()) this.displayedUploadName = firstFile.name;
    else
      this.displayedUploadName = `Batch Upload: ${files.length} files in total`;
  }

  private _resetFileUploadParam(): void {
    if (this.isUploading) return;

    this.uploadParam = emptyUploadFileParam();

    if (this.uploadFileInput) {
      this.uploadFileInput.nativeElement.value = null;
    }

    this.uploadIndex = -1;
    this.displayedUploadName = null;
    this.progress = null;

    if (!this.inDirFileName) {
      this.uploadDirName = null;
    }

    this.pagingController.firstPage();
    this.expandUploadPanel = false;
  }

  private _prepNextUpload(): UploadFileParam {
    if (!this.isUploading) return null;
    if (this._isSingleUpload()) return null;

    let i = this.uploadIndex; // if this is the first one, i will be -1
    let files = this.uploadParam.files;
    let next_i = i + 1;

    if (next_i >= files.length) return null;

    let next = files[next_i];
    if (!next) return null;

    this.uploadIndex = next_i;

    return {
      fileName: next.name,
      files: [next],
      ignoreOnDupName: this.uploadParam.ignoreOnDupName,
    };
  }

  private _updateUploadProgress(
    filename: string,
    loaded: number,
    total: number
  ) {
    // how many files left
    let remaining;
    let index = this.uploadIndex;
    if (index == -1) remaining = "";
    else {
      let files = this.uploadParam.files;
      if (!files) remaining = "";
      else {
        let len = files.length;
        if (index >= len) remaining = "";
        else remaining = `${len - this.uploadIndex - 1} file remaining`;
      }
    }

    // upload progress
    let p = Math.round((100 * loaded) / total).toFixed(2);
    let ps;
    if (p == "100.00") ps = `Processing '${filename}' ... ${remaining} `;
    else ps = `Uploading ${filename} ${p}% ${remaining} `;
    this.progress = ps;
  }

  private _doUpload(
    uploadParam: UploadFileParam,
    fetchOnComplete: boolean = true
  ) {
    uploadParam.parentFile = this.inDirFileKey;
    const onComplete = () => {
      if (fetchOnComplete) setTimeout(() => this.fetchFileInfoList(), 1_000);

      let next = this._prepNextUpload();
      if (!next) {
        this.progress = null;
        this.isUploading = false;
        this._resetFileUploadParam();
        this.fetchFileInfoList();
      } else {
        this._doUpload(next, false); // upload next file
      }
    };

    const abortUpload = () => {
      this.progress = null;
      this.isUploading = false;
      this.snackBar.open(`Failed to upload file ${name} `, "ok", {
        duration: 3000,
      });
      this._resetFileUploadParam();
    };

    const name = uploadParam.fileName;
    const uploadFileCallback = () => {
      this.uploadSub = this.fileService
        .uploadToMiniFstore(uploadParam)
        .subscribe({
          next: (event) => {
            if (event.type === HttpEventType.UploadProgress) {
              this._updateUploadProgress(
                uploadParam.fileName,
                event.loaded,
                event.total
              );
            }

            // TODO: refactor this later, this is so ugly
            if (event.type == HttpEventType.Response) {
              let fstoreRes = event.body;
              if (fstoreRes.error) {
                abortUpload();
                return;
              }

              // create the record in vfm
              this.http
                .post<any>(`vfm/open/api/file/create`, {
                  filename: uploadParam.fileName,
                  fstoreFileId: fstoreRes.data,
                  parentFile: uploadParam.parentFile,
                })
                .subscribe({
                  next: (resp) => {
                    if (resp.error) {
                      abortUpload();
                    }
                  },
                  complete: onComplete,
                  error: () => {
                    abortUpload();
                  },
                });
            }
          },
          error: () => {
            abortUpload();
          },
        });
    };

    if (!uploadParam.ignoreOnDupName) {
      uploadFileCallback();
    } else {
      let pf = uploadParam.parentFile
        ? encodeURIComponent(uploadParam.parentFile)
        : "";

      // preflight check whether the filename exists already
      this.http
        .get<any>(
          `vfm/open/api/file/upload/duplication/preflight?fileName=${encodeURIComponent(
            name
          )}&parentFileKey=${pf}`
        )
        .subscribe({
          next: (resp) => {
            if (resp.error) {
              this.snackBar.open(resp.msg, "ok", { duration: 6000 });
              return;
            }
            let isDuplicate = resp.data;
            if (!isDuplicate) {
              uploadFileCallback();
            } else {
              this._updateUploadProgress(uploadParam.fileName, 100, 100);

              // skip this file, it exists already
              onComplete();
            }
          },
        });
    }
  }

  private _isSingleUpload() {
    return !this._isMultipleUpload();
  }

  private _isMultipleUpload() {
    return this.uploadParam.files.length > 1;
  }

  onRowClicked(evt: any, row: FileInfo, idx: number) {
    // a long press already opened the menu; the click that follows must not act too
    if (this.suppressRowClick) {
      this.suppressRowClick = false;
      return;
    }

    if (this.inFolderNo) {
      this.openFileOnClick(row, idx);
      return;
    }

    if (evt.metaKey) {
      this.bookmarkFile(row);
      return;
    }

    if (row.isDir) {
      this.dirComicCache[row.uuid] = row.isComic;
      this.goToDir(row.uuid, row.isComic);
      return;
    }
    this.openFileOnClick(row, idx);
  }

  /**
   * A file row's click shows the file: a displayable one in its viewer, a Zip's
   * entries in the tree dialog. The expanded panel's tree button is a shortcut
   * on the same surface, not the only way in.
   */
  private openFileOnClick(row: FileInfo, idx: number): void {
    if (row.isDisplayable) {
      this.preview(row, idx);
      return;
    }
    if (this.canPreviewZipTree(row)) {
      this.previewZipTree(row);
    }
  }

  /**
   * Whether the row's menu opens. A wide screen keeps the native menu inside a
   * directory; elsewhere the tray and Open Directory apply, and a phone's
   * virtual folder has Download for files only.
   */
  canShowRowMenu(row: FileInfo): boolean {
    if (!row) {
      return false;
    }
    if (!this.env.isMobile() && this.inDirFileKey) {
      return false;
    }
    if (!this.inFolderNo) {
      return true;
    }
    return !this.env.isMobile() || !!row.isFile;
  }

  /**
   * Desktop entry, plus the contextmenu a phone fires for the same press the
   * long-press timer watches: the native menu is replaced wherever ours opens,
   * and on a phone never appears over a row at all.
   */
  onRowContextMenu(event: MouseEvent, row: FileInfo): void {
    this.clearLongPress();
    const menuWillOpen = this.canShowRowMenu(row);
    if (this.env.isMobile() || menuWillOpen) {
      event.preventDefault();
    }
    if (menuWillOpen) {
      this.openRowMenu(row, event.clientX, event.clientY);
    }
  }

  /** Mobile entry: press and hold a row for half a second */
  onRowTouchStart(event: TouchEvent, row: FileInfo): void {
    if (!this.env.isMobile() || !this.canShowRowMenu(row)) {
      return;
    }
    const touch = event.touches[0];
    if (!touch) {
      return;
    }
    this.clearLongPress();
    this.longPressStart = { x: touch.clientX, y: touch.clientY };
    this.longPressTimer = setTimeout(() => {
      this.longPressTimer = null;
      // the click that ends this press belongs to the menu, not to the row
      this.suppressRowClick = true;
      this.suppressRowClickTimer = setTimeout(() => {
        this.suppressRowClick = false;
        this.suppressRowClickTimer = null;
      }, 800);
      this.openRowMenu(row, touch.clientX, touch.clientY);
    }, 500);
  }

  /** A finger that travels is scrolling, not holding */
  onRowTouchMove(event: TouchEvent): void {
    if (!this.longPressTimer) {
      return;
    }
    const touch = event.touches[0];
    if (!touch) {
      return;
    }
    if (
      Math.abs(touch.clientX - this.longPressStart.x) > 10 ||
      Math.abs(touch.clientY - this.longPressStart.y) > 10
    ) {
      this.clearLongPress();
    }
  }

  onRowTouchEnd(): void {
    this.clearLongPress();
  }

  /** Open the directory that holds the row, landed on the page that holds it */
  locateRowPage(): void {
    const row = this.menuRow;
    if (!row) {
      return;
    }
    // a leftover "find this file" filter would ride into the destination listing
    this.searchParam = {};
    this.resolveRowParent(row, (parentKey) => {
      if (parentKey) {
        this.nav.navigateTo(NavType.MANAGE_FILES, [
          {
            parentDirKey: parentKey,
            parentDirComic: this.dirComicCache[parentKey] || false,
            targetFileKey: row.uuid,
          },
        ]);
      } else {
        this.nav.navigateTo(NavType.MANAGE_FILES, []);
      }
    });
  }

  /**
   * Rows carry their parent's name only, so ask for its key when an item is
   * picked. A null parent means the row sits in the root listing.
   */
  private resolveRowParent(
    row: FileInfo,
    then: (parentKey: string) => void
  ): void {
    this.http
      .get<any>(`vfm/open/api/file/parent?fileKey=${row.uuid}`)
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            this.snackBar.open(resp.msg, "ok", { duration: 6000 });
            return;
          }
          then(resp.data ? resp.data.fileKey : null);
        },
        error: (err) => {
          console.log(err);
          this.snackBar.open("Request failed, unknown error", "ok", {
            duration: 3000,
          });
        },
      });
  }

  private openRowMenu(row: FileInfo, x: number, y: number): void {
    if (this.rowMenuTrigger.menuOpen) {
      return;
    }
    this.menuRow = row;
    this.rowMenuPosition = { x: x + "px", y: y + "px" };
    // the overlay measures the anchor as it attaches, and change detection has
    // not flushed the position binding yet, so write it to the element first
    const anchor = this.rowMenuAnchor?.nativeElement as HTMLElement;
    if (anchor) {
      anchor.style.left = this.rowMenuPosition.x;
      anchor.style.top = this.rowMenuPosition.y;
    }
    this.rowMenuTrigger.openMenu();
  }

  private clearLongPress(): void {
    if (this.longPressTimer) {
      clearTimeout(this.longPressTimer);
      this.longPressTimer = null;
    }
  }

  sensitiveModeChecked(event, file) {
    file.sensitiveMode = event.checked ? "Y" : "N";
    console.log("checked?", file);
  }

  canUnpack(fi: FileInfo): boolean {
    return fi.name && fi.name.toLowerCase().endsWith(".zip");
  }

  /** A Zip file's tree can be previewed; the suffix test matches unpacking and isFile excludes a folder. */
  canPreviewZipTree(fi: FileInfo): boolean {
    return !!fi && fi.isFile && !!fi.name && fi.name.toLowerCase().endsWith(".zip");
  }

  /** Read the archive's structure and show it, without extracting anything. */
  previewZipTree(fi: FileInfo): void {
    if (!fi) {
      return;
    }
    this.fileService.fetchZipTree(fi.uuid).subscribe({
      next: (resp) => {
        if (resp.error) {
          this.snackBar.open(resp.msg, "ok", { duration: 6000 });
          return;
        }
        this.dialog.open(ZipTreePreviewComponent, {
          ...dialogSize(720),
          data: { fileKey: fi.uuid, name: fi.name, preview: resp.data },
        });
      },
      error: (err) => {
        console.log(err);
        this.snackBar.open(
          this.i18n.trl("manage-files", "requestFailedUnknownError"),
          "ok",
          { duration: 3000 }
        );
      },
    });
  }

  unpack(fi: FileInfo) {
    this.http
      .post<any>(`vfm/open/api/file/unpack`, {
        fileKey: fi.uuid,
        parentFileKey: this.inDirFileKey,
      })
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            this.snackBar.open(resp.msg, "ok", { duration: 6000 });
            return;
          }
          this.fetchFileInfoList();
          this.snackBar.open(`Unpacking ${fi.name}, please be patient.`, "ok", {
            duration: 3000,
          });
          this.curr = null;
        },
      });
    return false;
  }

  /**
   * Generate temporary token for downloading
   */
  generateTempToken(u: FileInfo): void {
    if (!u) return;

    this.fileService.generateFileTempToken(u.uuid).subscribe({
      next: (resp) => {
        let url = this._concatTempFileDownloadUrl(resp.data);

        const dialogRef: MatDialogRef<ConfirmDialogComponent, boolean> =
          this.dialog.open(ConfirmDialogComponent, {
            ...dialogSize(700),
            data: {
              title: "Share File",
              msg: ["Link to download this file:", url],
              isNoBtnDisplayed: false,
            },
          });

        copyToClipboard(url);
        this.snackBar.open("Link copied to clipboard", "ok", {
          duration: 3000,
        });

        dialogRef.afterClosed().subscribe((confirm) => {
          // do nothing
        });
      },
    });
  }

  fetchBottomUpDirTree(dirKey) {
    if (!dirKey) {
      return;
    }
    let req: FetchDirTreeReq | null = { fileKey: dirKey };
    this.http
      .post<any>(`/vfm/open/api/file/dir/bottom-up-tree`, req)
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            this.snackBar.open(resp.msg, "ok", { duration: 6000 });
            return;
          }
          let dat: DirBottomUpTreeNode = resp.data;
          let b = "";
          while (dat) {
            b += "/" + dat.name;
            dat = dat.child;
          }
          this.inDirFileName = b;
        },
        error: (err) => {
          console.log(err);
          this.snackBar.open("Request failed, unknown error", "ok", {
            duration: 3000,
          });
        },
      });
  }

  popDirTree() {
    let ref = this.dialog.open(DirTreeNavComponent, {
      ...dialogSize(800),
      data: {},
    });
    ref.componentInstance.selectedEmiter.subscribe((dat) => {
      this.expandUploadPanel = false;
      this.makingDir = false;
      this.nav.navigateTo(NavType.MANAGE_FILES, [
        { parentDirKey: dat.fileKey },
      ]);
      ref.close();
    });
  }

  bookmarkFile(f: FileInfo) {
    if (!f) {
      return;
    }

    const hadBookmarks = !this.fileBookmark.isEmpty();
    if (!this.fileBookmark.has(f.uuid)) {
      this.fileBookmark.add({
        fileType: f.fileType,
        thumbnailUrl: f.thumbnailUrl,
        fileKey: f.uuid,
        name: f.name,
        parentFile: this.inDirFileKey,
      });
    } else {
      this.fileBookmark.del(f.uuid);
    }
    this.curr = null;
    this.closeTrayIfBookmarkEmpty(hadBookmarks);
  }

  /** The tray is not the actor here, so its `closed` output never fires. */
  private closeTrayIfBookmarkEmpty(hadBookmarks: boolean) {
    if (hadBookmarks && this.trayOpen && this.fileBookmark.isEmpty()) {
      this.trayOpen = false;
    }
  }

  showFileBookmark() {
    this.trayOpen = true;
  }

  onTrayClosed() {
    this.trayOpen = false;
    setTimeout(() => this.fetchFileInfoList(), 300);
  }

  onSearchNameKeyUp(event) {
    this.isEnterKeyPressed(event) && this.fetchFileInfoList();
    event.preventDefault();
  }

  onSearchFileKeyKeyUp(event) {
    this.isEnterKeyPressed(event) && this.fetchFileInfoList();
    event.preventDefault();
  }

  pageChanged(evt: Paging) {
    this.expandUploadPanel = false;
    this.makingDir = false;
    this.fetchFileInfoList();

    // keep targetPage in URL synced with current page
    if (this.inDirFileKey) {
      let path = this.location.path();
      // strip consumed one-shot params after initial resume
      path = path.replace(/;autoPreview=true/g, '');
      path = path.replace(/;targetFileKey=[^;]*/g, '');
      const newParam = `;targetPage=${evt.page}`;
      const cleanPath = path.includes(';targetPage=')
        ? path.replace(/;targetPage=\d+/, newParam)
        : path + newParam;
      this.location.replaceState(cleanPath);

    }
  }

  /**
   * Handle drag-and-drop reorder
   */
  onDrop(event: CdkDragDrop<FileInfo[] | any>) {
    // Note: with sorting disabled, currentIndex === previousIndex always.
    // Use dragOverIndex (tracked via cdkDragMoved) for actual drop position.
    if (this.isReordering) return;

    const movedFile = event.item.data;

    // Check if this is a tray-sourced drop (TempFile has fileKey but no uuid)
    if (movedFile.fileKey && !movedFile.uuid) {
      // Tray-sourced drop
      const tempFile = movedFile;

      if (tempFile.parentFile !== this.inDirFileKey) {
        this.snackBar.open("Cannot reorder: file does not belong to current directory", "ok", { duration: 4000 });
        return;
      }

      const ni = event.currentIndex;
      const afterFile = ni > 0 ? this.fileInfoList[ni - 1] : null;
      const beforeFile = ni < this.fileInfoList.length ? this.fileInfoList[ni] : null;

      this.isReordering = true;
      this.http.post<any>('vfm/open/api/file/reorder', {
        fileKey: tempFile.fileKey,
        parentFile: this.inDirFileKey,
        beforeKey: beforeFile ? beforeFile.uuid : '',
        afterKey: afterFile ? afterFile.uuid : '',
      }).subscribe({
        next: (resp) => {
          this.isReordering = false;
          if (resp.error) {
            this.snackBar.open(resp.msg, "ok", { duration: 6000 });
            return;
          }
          this.snackBar.open("File reordered successfully", "ok", { duration: 3000 });
          this.fetchFileInfoList();
        },
        error: () => {
          this.isReordering = false;
          this.snackBar.open("Reorder failed, unknown error", "ok", { duration: 3000 });
        }
      });
      return;
    }

    // Internal reorder (FileInfo)
    // Sorting is disabled, so compute drop position from the last drag event's clientY.
    if (this.lastDragClientY < 0) return;
    const sourceIndex = event.previousIndex;
    const dropIndex = this.computeDropIndex(this.lastDragClientY);
    this.lastDragClientY = -1;
    if (dropIndex < 0 || dropIndex === sourceIndex) return;

    // Remove the dragged file from consideration
    const withoutDragged = [...this.fileInfoList];
    withoutDragged.splice(sourceIndex, 1);

    // Convert dropIndex (original list position, includes source) to position without source
    let insertIndex = dropIndex;
    if (dropIndex > sourceIndex) {
      insertIndex--;
    }

    const afterFile = insertIndex > 0 ? withoutDragged[insertIndex - 1] : null;
    const beforeFile = insertIndex < withoutDragged.length ? withoutDragged[insertIndex] : null;

    this.isReordering = true;
    this.http.post<any>('vfm/open/api/file/reorder', {
      fileKey: movedFile.uuid,
      parentFile: this.inDirFileKey,
      beforeKey: beforeFile ? beforeFile.uuid : '',
      afterKey: afterFile ? afterFile.uuid : '',
    }).subscribe({
      next: (resp) => {
        this.isReordering = false;
        if (resp.error) {
          this.snackBar.open(resp.msg, "ok", { duration: 6000 });
          return;
        }
        this.fetchFileInfoList();
      },
      error: () => {
        this.isReordering = false;
        this.snackBar.open("Reorder failed, unknown error", "ok", { duration: 3000 });
        this.fetchFileInfoList();
      }
    });
  }

  onCdkDragStarted(i: number) {
    this.curr = null;
    this.draggedRowIndex = i;
  }

  onCdkDragMoved(event: CdkDragMove, _row: FileInfo, _sourceIndex: number) {
    this.dragOverIndex = this.computeDropIndex(event.pointerPosition.y);
    this.lastDragClientY = event.pointerPosition.y;
  }

  computeDropIndex(pointerY: number): number {
    const el = this.tableWrapper?.nativeElement as HTMLElement;
    if (!el) return -1;
    const rows = el.querySelectorAll('.file-row:not(.cdk-drag-placeholder)');
    let targetIndex = this.fileInfoList.length;
    for (let idx = 0; idx < rows.length; idx++) {
      const r = rows[idx] as HTMLElement;
      const rect = r.getBoundingClientRect();
      if (pointerY < rect.top + rect.height * 0.1) {
        targetIndex = idx;
        break;
      }
    }
    return targetIndex;
  }

  onCdkDragEnded() {
    this.dragOverIndex = -1;
    this.draggedRowIndex = -1;
  }

  onTrayDragOver(event: DragEvent) {
    // Only handle our tray drags (they set JSON data in dataTransfer)
    if (!event.dataTransfer || event.dataTransfer.types.indexOf('application/json') < 0) {
      this.dragOverIndex = -1;
      return;
    }
    event.preventDefault();
    event.dataTransfer.dropEffect = 'move';
    this.dragOverIndex = this.computeDropIndex(event.clientY);
  }

  onTrayDrop(event: DragEvent) {
    if (!event.dataTransfer) return;
    const raw = event.dataTransfer.getData('application/json');
    if (!raw) return;
    event.preventDefault();
    this.dragOverIndex = -1;

    if (this.orderBy !== 'custom') {
      this.snackBar.open("Switch to custom sort mode to reorder files", "ok", { duration: 3000 });
      return;
    }
    if (this.isReordering) return;

    let tempFile: {fileKey: string, parentFile: string};
    try { tempFile = JSON.parse(raw); } catch (e) { return; }

    if (tempFile.parentFile !== this.inDirFileKey) {
      this.snackBar.open("Cannot reorder: file does not belong to current directory", "ok", { duration: 4000 });
      return;
    }

    const dropIndex = this.computeDropIndex(event.clientY);

    // Compute beforeKey (file AFTER the moved file) and afterKey (file BEFORE the moved file)
    const beforeFile = dropIndex < this.fileInfoList.length ? this.fileInfoList[dropIndex] : null;
    const afterFile = dropIndex > 0 ? this.fileInfoList[dropIndex - 1] : null;

    this.isReordering = true;
    this.http.post<any>('vfm/open/api/file/reorder', {
      fileKey: tempFile.fileKey,
      parentFile: this.inDirFileKey,
      beforeKey: beforeFile ? beforeFile.uuid : '',
      afterKey: afterFile ? afterFile.uuid : '',
    }).subscribe({
      next: (resp) => {
        this.isReordering = false;
        if (resp.error) {
          this.snackBar.open(resp.msg, "ok", { duration: 6000 });
          return;
        }
        this.snackBar.open("File reordered successfully", "ok", { duration: 3000 });
        this.fetchFileInfoList();
      },
      error: () => {
        this.isReordering = false;
        this.snackBar.open("Reorder failed, unknown error", "ok", { duration: 3000 });
      }
    });
  }

  /**
   * Called when orderBy dropdown value changes
   */
  onOrderByChange() {
    if (this.orderBy === 'size') {
      // size ranks files only, so picking it narrows the mixture down to files;
      // largest first is the useful default, and it is never remembered
      if (this.searchParam.fileType !== FileType.FILE) {
        this.searchParam.fileType = FileType.FILE;
      }
      this.orderByDir = 'desc';
      this.fetchFileInfoList();
      return;
    }
    if (this.orderBy === 'name') {
      this.orderByDir = 'asc';
    } else if (this.orderBy === 'time') {
      this.orderByDir = 'desc';
    }
    if (!this.currentDirIsComic && !this.inFolderNo) {
      const body: any = {
        orderBy: this.orderBy,
        dirKey: this.inDirFileKey || '',
      };
      if (this.orderBy !== 'custom') {
        body.orderDir = this.orderByDir;
      }
      this.http.post('vfm/open/api/file/order-by-preference', body).subscribe();
    }
    this.fetchFileInfoList();
  }

  /**
   * Called when the file type filter changes. Size ranks files only, so leaving
   * File while it is the active sort drops back to the order this directory
   * would open with: its stored preference, or the default.
   */
  async onFileTypeChange(): Promise<void> {
    if (this.orderBy === 'size' && this.searchParam.fileType !== FileType.FILE) {
      this.orderBy = 'time';
      this.orderByDir = 'desc';
      if (!this.currentDirIsComic && !this.inFolderNo) {
        await this.fetchOrderByPreference();
      }
    }
    this.fetchFileInfoList();
  }

  /**
   * Called when order direction dropdown value changes
   */
  onOrderByDirChange() {
    // a size sort is transient, so it is never written back as the preference
    if (!this.currentDirIsComic && !this.inFolderNo && this.orderBy !== 'size') {
      this.http.post('vfm/open/api/file/order-by-preference', {
        orderBy: this.orderBy,
        orderDir: this.orderByDir,
        dirKey: this.inDirFileKey || '',
      }).subscribe();
    }
    this.fetchFileInfoList();
  }

  private fetchOrderByPreference(): Promise<void> {
    const dirKey = encodeURIComponent(this.inDirFileKey || '');
    const orderByAtReq = this.orderBy;
    const orderByDirAtReq = this.orderByDir;
    // size is transient: when there is no usable stored preference, a size sort
    // falls back to time/desc, and a stored size value is never applied
    const apply = (stored: any) => {
      // discard stale response if the user changed sort state while the request was in flight
      if (this.orderBy !== orderByAtReq || this.orderByDir !== orderByDirAtReq) {
        return;
      }
      if (this.orderBy === 'size') {
        this.orderBy = 'time';
        this.orderByDir = 'desc';
      }
      if (stored && stored.orderBy !== 'size') {
        if (stored.orderBy) {
          this.orderBy = stored.orderBy;
        }
        if (stored.orderDir) {
          this.orderByDir = stored.orderDir;
        }
      }
    };
    return this.http.get<any>(`vfm/open/api/file/order-by-preference?dirKey=${dirKey}`)
      .toPromise()
      .then((resp) => apply(resp && !resp.error ? resp.data : null))
      .catch(() => apply(null));
  }

  trl(k) {
    return this.i18n.trl("manage-files", k)
  }

  /**
   * Get thumbnail URL for a file/directory
   * For files: use the cached thumbnailUrl from API response
   * For directories: fetch and cache the thumbnail URL
   */
  getThumbnailUrl(file: FileInfo): string {
    if (!file) return null;

    // For files, use the existing thumbnailUrl from API
    if (file.isFile && file.thumbnailUrl) {
      return file.thumbnailUrl;
    }

    // For directories, check cache first
    if (file.isDir) {
      if (this.dirThumbnailCache.has(file.uuid)) {
        return this.dirThumbnailCache.get(file.uuid);
      }
      // Fetch directory thumbnail asynchronously
      this.fetchDirThumbnail(file);
      return null;
    }

    return null;
  }

  /**
   * Fetch directory thumbnail from API (single)
   * @deprecated Use fetchDirThumbnailsBatch for multiple directories
   */
  fetchDirThumbnail(file: FileInfo): void {
    if (!file || !file.isDir) return;

    this.http
      .post<any>(`vfm/open/api/file/dir-thumbnail`, {
        dirFileKey: file.uuid
      })
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            return;
          }
          if (resp.data && resp.data.fstoreToken) {
            const url = "fstore/file/raw?key=" + encodeURIComponent(resp.data.fstoreToken);
            this.dirThumbnailCache.set(file.uuid, url);
          }
        },
        error: (err) => {
          // Silently fail if thumbnail fetch fails
        }
      });
  }

  /**
   * Fetch directory thumbnails in batch from API for better performance
   */
  fetchDirThumbnailsBatch(dirUuids: string[]): void {
    if (!dirUuids || dirUuids.length === 0) return;

    this.http
      .post<any>(`vfm/open/api/file/dir-thumbnail/batch`, {
        dirFileKeys: dirUuids
      })
      .subscribe({
        next: (resp) => {
          if (resp.error) {
            return;
          }
          if (resp.data && Array.isArray(resp.data)) {
            for (const item of resp.data) {
              if (item.dirFileKey && item.fstoreToken) {
                const url = "fstore/file/raw?key=" + encodeURIComponent(item.fstoreToken);
                this.dirThumbnailCache.set(item.dirFileKey, url);
              }
            }
          }
        },
        error: (err) => {
          // Silently fail if batch thumbnail fetch fails
        }
      });
  }

  /**
   * Whether the Preview cell draws this directory's known cover inside its
   * folder glyph. The compact layout has no switch, so a phone always previews;
   * unknown covers and every file row keep today's markup.
   */
  showDirCover(f: FileInfo): boolean {
    return (
      !!f &&
      f.isDir &&
      (this.folderPreview || this.env.isMobile()) &&
      this.hasThumbnail(f)
    );
  }

  /**
   * A cached cover whose token expired (or that 404s) is forgotten, so the row
   * falls back to the plain folder glyph instead of holding a broken image.
   */
  onDirCoverError(f: FileInfo): void {
    if (f && f.uuid) {
      this.dirThumbnailCache.delete(f.uuid);
    }
  }

  /**
   * Check if a file/directory has a thumbnail available for tooltip
   */
  hasThumbnail(file: FileInfo): boolean {
    if (!file) return false;

    // For files, check if thumbnailUrl exists
    if (file.isFile) {
      return !!file.thumbnailUrl;
    }

    // For directories, check if we have a cached thumbnail
    if (file.isDir) {
      return this.dirThumbnailCache.has(file.uuid);
    }

    return false;
  }
}
