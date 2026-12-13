import { NestedTreeControl } from '@angular/cdk/tree';
import { Component, ElementRef, Inject, ViewChild } from '@angular/core';
import { MAT_DIALOG_DATA, MatDialog, MatDialogRef } from '@angular/material/dialog';
import { MatSnackBar } from '@angular/material/snack-bar';
import { MatTreeNestedDataSource } from '@angular/material/tree';
import {
  guessFileIconClz,
  isDocx,
  isImageByName,
  isPdf,
  isTxt,
  isWebpage,
  resolveSize,
} from 'src/common/file';
import { dialogSize } from 'src/common/dialog-size';
import {
  ZipTreePreview,
  ZipTreeNode,
  ZIP_TREE_TRUNCATED_BY_DEPTH,
  ZIP_TREE_TRUNCATED_BY_ENTRIES,
} from 'src/common/zip-tree';
import { FileInfoService } from '../file-info.service';
import { I18n } from '../i18n.service';
import { ImageViewerComponent } from '../image-viewer/image-viewer.component';
import { NavigationService } from '../navigation.service';
import { NavType } from '../routes';

type EntryAction = 'download' | 'preview';

type DocumentKind = 'pdf' | 'txt' | 'webpage';

type ViewerKind = DocumentKind | 'docx' | 'image';

/** The document viewers take the entry's page-memory identity; Word's keeps none. */
const documentViewers: Record<DocumentKind, NavType> = {
  pdf: NavType.PDF_VIEWER,
  txt: NavType.TXT_VIEWER,
  webpage: NavType.WEBPAGE_VIEWER,
};

/** What one action does with its minted key, and the refusal it reports. */
interface ActionDelivery {
  deliver: (node: ZipTreeNode, key: string) => void;
  failureKey: string;
}

/** What the manage-files page hands the dialog. */
export interface ZipTreePreviewData {
  /** the archive's file key, used to mint an entry's download token */
  fileKey: string;
  /** the archive's file name, shown in the title */
  name: string;
  /** the tree the endpoint returned */
  preview: ZipTreePreview;
}

@Component({
  selector: 'app-zip-tree-preview',
  templateUrl: './zip-tree-preview.component.html',
  styleUrls: ['./zip-tree-preview.component.css'],
})
export class ZipTreePreviewComponent {
  readonly depthReason = ZIP_TREE_TRUNCATED_BY_DEPTH;
  readonly entriesReason = ZIP_TREE_TRUNCATED_BY_ENTRIES;
  /** the prompt is sized like every other dialog, through the shared helper */
  readonly promptSize = dialogSize(360);

  treeControl = new NestedTreeControl<ZipTreeNode>((node) => node.children);
  dataSource = new MatTreeNestedDataSource<ZipTreeNode>();

  /** the file entry the Download action acts on, if any */
  selected: ZipTreeNode | null = null;

  /** true while an encrypted entry waits for its password */
  promptOpen = false;
  /** the last refusal, shown inside the prompt until the next attempt */
  passwordError: string | null = null;
  /** the action the open prompt confirms, so it labels and delivers as that action */
  promptAction: EntryAction = 'download';
  /** true from an action's mint until its response, so the dialog holds one attempt */
  minting = false;

  /** the delivery and the refusal each action owns, so a third action adds a row */
  private readonly actions: Record<EntryAction, ActionDelivery> = {
    download: {
      deliver: (node, key) => window.open(this.rawUrl(key), '_parent'),
      failureKey: 'downloadFailed',
    },
    preview: {
      deliver: (node, key) => this.openPreview(node, key),
      failureKey: 'previewFailed',
    },
  };

  /**
   * The prompt's own field. It is the only place the password lives: it is
   * wiped as the request is handed off, and the prompt's *ngIf recreates the
   * input on the next open, so no value outlives one attempt.
   */
  @ViewChild('passwordInput') passwordInput?: ElementRef<HTMLInputElement>;

  constructor(
    public dialogRef: MatDialogRef<ZipTreePreviewComponent, void>,
    @Inject(MAT_DIALOG_DATA) public data: ZipTreePreviewData,
    private fileService: FileInfoService,
    private snackBar: MatSnackBar,
    private dialog: MatDialog,
    private nav: NavigationService,
    private i18n: I18n
  ) {
    // the response's root is a nameless folder; the archive's own top level is
    // what the user came to see
    const roots = this.data.preview.tree?.children || [];
    this.dataSource.data = roots;
    this.treeControl.dataNodes = roots;
    // top-level folders open, anything opened from there waits for a click
    roots.forEach((node) => this.treeControl.expand(node));
  }

  hasChild(_: number, node: ZipTreeNode): boolean {
    return !!node.children && node.children.length > 0;
  }

  /** An empty folder has no children, so it reaches the leaf template. */
  iconOf(node: ZipTreeNode): string {
    return node.dir ? 'bi-folder-fill' : guessFileIconClz(node);
  }

  sizeOf(node: ZipTreeNode): string {
    return resolveSize(node.size || 0);
  }

  hasReason(reason: string): boolean {
    return !!this.data.preview.truncatedReasons?.includes(reason);
  }

  isSelected(node: ZipTreeNode): boolean {
    return this.selected === node;
  }

  canPreview(): boolean {
    const node = this.selected;
    if (!node || node.dir || node.index === undefined) {
      return false;
    }
    return this.viewerOf(node.name) !== null;
  }

  /** The viewer a normal file of the same basename opens in; null when there is none. */
  private viewerOf(name: string): ViewerKind | null {
    if (isPdf(name)) {
      return 'pdf';
    }
    if (isTxt(name)) {
      return 'txt';
    }
    if (isWebpage(name)) {
      return 'webpage';
    }
    if (isDocx(name)) {
      return 'docx';
    }
    if (isImageByName(name)) {
      return 'image';
    }
    return null;
  }

  previewSelected(): void {
    const node = this.selected;
    if (this.minting || this.promptOpen || !this.canPreview()) {
      return;
    }
    if (node.encrypted) {
      this.openPasswordPrompt('preview');
      return;
    }
    this.mintFor('preview', node, (msg) =>
      this.snackBar.open(msg, 'ok', { duration: 6000 })
    );
  }

  /** One file at a time: picking the selected row again clears it. */
  toggleSelection(node: ZipTreeNode): void {
    // the password prompt is modal: the entry it asks for must not change
    if (this.promptOpen || node.dir) {
      return;
    }
    this.selected = this.selected === node ? null : node;
  }

  onRowKeydown(event: KeyboardEvent, node: ZipTreeNode): void {
    if (event.key !== 'Enter' && event.key !== ' ') {
      return;
    }
    // Space would otherwise scroll the dialog's content
    event.preventDefault();
    this.toggleSelection(node);
  }

  /**
   * A plain entry mints a key and downloads in this page. An encrypted one
   * asks for the password first; the prompt's Download does the mint, so a
   * refusal leaves the page where it is.
   */
  downloadSelected(): void {
    const node = this.selected;
    if (this.minting || this.promptOpen || !node || node.dir || node.index === undefined) {
      return;
    }
    if (node.encrypted) {
      this.openPasswordPrompt('download');
      return;
    }
    this.mintFor('download', node, (msg) =>
      this.snackBar.open(msg, 'ok', { duration: 6000 })
    );
  }

  /** Confirm in the prompt: wipe the field, then mint with what it held. */
  submitPassword(): void {
    const node = this.selected;
    const input = this.passwordInput?.nativeElement;
    if (
      this.minting ||
      !this.promptOpen ||
      !node ||
      node.dir ||
      node.index === undefined ||
      !input
    ) {
      return;
    }
    const password = input.value;
    // the request is the only holder of the password from here on
    input.value = '';
    this.passwordError = null;
    this.mintFor(
      this.promptAction,
      node,
      (msg) => (this.passwordError = msg),
      password
    );
  }

  private openPasswordPrompt(action: EntryAction): void {
    this.promptAction = action;
    this.passwordError = null;
    this.promptOpen = true;
  }

  /** Cancel or Escape: the field is emptied and nothing is requested. */
  closePasswordPrompt(): void {
    const input = this.passwordInput?.nativeElement;
    if (input) {
      input.value = '';
    }
    this.promptOpen = false;
    this.passwordError = null;
  }

  /** Mint for one action of the selected entry; a refusal reports through onFailure. */
  private mintFor(
    action: EntryAction,
    node: ZipTreeNode,
    onFailure: (msg: string) => void,
    password?: string
  ): void {
    if (this.minting) {
      return;
    }
    this.minting = true;
    const { deliver, failureKey } = this.actions[action];
    this.fileService
      .mintZipEntryToken(this.data.fileKey, node.index, password)
      .subscribe({
        next: (resp) => {
          this.minting = false;
          if (resp.error) {
            onFailure(resp.msg);
            return;
          }
          if (this.promptOpen) {
            this.closePasswordPrompt();
          }
          deliver(node, resp.data);
        },
        error: () => {
          this.minting = false;
          onFailure(this.i18n.trl('zip-tree-preview', failureKey));
        },
      });
  }

  /** The entry is a normal file's viewer choice made from its basename. */
  private openPreview(node: ZipTreeNode, key: string): void {
    const name = node.name;
    const url = this.rawUrl(key);
    const kind = this.viewerOf(name);
    switch (kind) {
      case 'image':
        this.dialog.open(ImageViewerComponent, {
          data: { name, url, rotate: false },
        });
        return;
      case 'docx':
        this.openRoute(NavType.DOCX_VIEWER, { name, url });
        return;
      case 'pdf':
      case 'txt':
      case 'webpage':
        this.openRoute(documentViewers[kind], {
          name,
          url,
          uuid: this.entryId(node),
        });
    }
  }

  /** The tree closes first, so back from the viewer lands on the folder it was opened from. */
  private openRoute(type: NavType, params: Record<string, string>): void {
    this.dialogRef.close();
    this.nav.navigateTo(type, [params]);
  }

  /** The PDF viewer remembers a page per identity, so one entry never inherits another's. */
  private entryId(node: ZipTreeNode): string {
    return `${this.data.fileKey}:${node.index}`;
  }

  private rawUrl(key: string): string {
    return `fstore/file/raw?key=${encodeURIComponent(key)}`;
  }
}
