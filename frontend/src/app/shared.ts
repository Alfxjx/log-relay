import { Component, EventEmitter, Input, Output, Pipe, PipeTransform } from '@angular/core';

@Pipe({ name: 'bytes', standalone: true })
export class BytesPipe implements PipeTransform {
  transform(bytes: number | null | undefined): string {
    if (!bytes) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    const index = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
    return `${(bytes / 1024 ** index).toFixed(index === 0 ? 0 : 2)} ${units[index]}`;
  }
}

@Pipe({ name: 'localTime', standalone: true })
export class LocalTimePipe implements PipeTransform {
  transform(iso: string | undefined): string {
    return iso ? new Date(iso).toLocaleString() : '—';
  }
}

@Component({
  selector: 'lr-page-error',
  standalone: true,
  template: `
    <div class="page-error">
      <span role="alert">加载失败。{{ message }}</span>
      <button class="btn small" type="button" (click)="retry.emit()">重试</button>
    </div>
  `,
})
export class PageErrorComponent {
  @Input({ required: true }) message!: string;
  @Output() readonly retry = new EventEmitter<void>();
}
