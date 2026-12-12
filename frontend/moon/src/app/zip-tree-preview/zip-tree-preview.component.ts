import { NestedTreeControl } from '@angular/cdk/tree';
import { Component, ElementRef, Inject, ViewChild } from '@angular/core';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import { MatSnackBar } from '@angular/material/snack-bar';
import { MatTreeNestedDataSource } from '@angular/material/tree';
import { guessFileIconClz, resolveSize } from 'src/common/file';
import { dialogSize } from 'src/common/dialog-size';
import {
  ZipTreePreview,
  ZipTreeNode,
  ZIP_TREE_TRUNCATED_BY_DEPTH,
  ZIP_TREE_TRUNCATED_BY_ENTRIES,
} from 'src/common/zip-tree';
import { FileInfoService } from '../file-info.service';
import { I18n } from '../i18n.service';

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
  /** true from the prompt's mint until its response, so it stays one request */
  minting = false;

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
   * A plain entry mints a key and downloads in its own tab. An encrypted one
   * asks for the password first: the prompt's Download does the mint, so the
   * tab still opens on that click and Cancel opens nothing.
   */
  downloadSelected(): void {
    const node = this.selected;
    if (this.minting || this.promptOpen || !node || node.dir || node.index === undefined) {
      return;
    }
    if (node.encrypted) {
      this.passwordError = null;
      this.promptOpen = true;
      return;
    }
    this.mintEntry(node, (msg) =>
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
    this.minting = true;
    this.mintEntry(node, (msg) => (this.passwordError = msg), password);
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

  /**
   * Mint a key for the entry, then let the browser fetch it from the raw
   * download URL in the tab opened on the click. The caller owns where a
   * refusal is reported; the prompt closes itself when it is still open.
   */
  private mintEntry(
    node: ZipTreeNode,
    onFailure: (msg: string) => void,
    password?: string
  ): void {
    // the tab opens on the click itself, so the popup blocker does not see a
    // window opened after an async round trip
    const tab = window.open('', '_blank');

    this.fileService
      .mintZipEntryToken(this.data.fileKey, node.index, password)
      .subscribe({
        next: (resp) => {
          this.minting = false;
          if (resp.error) {
            this.closeDownloadTab(tab);
            onFailure(resp.msg);
            return;
          }
          if (this.promptOpen) {
            this.closePasswordPrompt();
          }
          const url = `fstore/file/raw?key=${encodeURIComponent(resp.data)}`;
          if (tab) {
            tab.location.href = url;
            return;
          }
          window.open(url, '_blank');
        },
        error: () => {
          this.minting = false;
          this.closeDownloadTab(tab);
          onFailure(this.i18n.trl('zip-tree-preview', 'downloadFailed'));
        },
      });
  }

  private closeDownloadTab(tab: Window): void {
    if (tab) {
      tab.close();
    }
  }
}
