import { NestedTreeControl } from '@angular/cdk/tree';
import { Component, Inject } from '@angular/core';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import { MatSnackBar } from '@angular/material/snack-bar';
import { MatTreeNestedDataSource } from '@angular/material/tree';
import { guessFileIconClz, resolveSize } from 'src/common/file';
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

  treeControl = new NestedTreeControl<ZipTreeNode>((node) => node.children);
  dataSource = new MatTreeNestedDataSource<ZipTreeNode>();

  /** the file entry the Download action acts on, if any */
  selected: ZipTreeNode | null = null;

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
    if (node.dir) {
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
   * Mint a key for the selected entry, then let the browser fetch it from the
   * raw download URL in its own tab. The archive stays untouched server-side.
   */
  downloadSelected(): void {
    const node = this.selected;
    if (!node || node.dir || node.index === undefined) {
      return;
    }

    // the tab opens on the click itself, so the popup blocker does not see a
    // window opened after an async round trip
    const tab = window.open('', '_blank');

    this.fileService.mintZipEntryToken(this.data.fileKey, node.index).subscribe({
      next: (resp) => {
        if (resp.error) {
          this.closeDownloadTab(tab);
          this.snackBar.open(resp.msg, 'ok', { duration: 6000 });
          return;
        }
        const url = `fstore/file/raw?key=${encodeURIComponent(resp.data)}`;
        if (tab) {
          tab.location.href = url;
          return;
        }
        window.open(url, '_blank');
      },
      error: () => {
        this.closeDownloadTab(tab);
        this.snackBar.open(
          this.i18n.trl('zip-tree-preview', 'downloadFailed'),
          'ok',
          { duration: 6000 }
        );
      },
    });
  }

  private closeDownloadTab(tab: Window): void {
    if (tab) {
      tab.close();
    }
  }
}
