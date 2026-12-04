import { DestroyRef, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { finalize, Observable, Subscription } from 'rxjs';
import { ConsoleApi } from './api';
import { ConsoleSession } from './session';

export abstract class Page<T> {
  protected readonly api = inject(ConsoleApi);
  protected readonly session = inject(ConsoleSession);
  private readonly destroyRef = inject(DestroyRef);
  private request?: Subscription;
  readonly data = signal<T | null>(null);
  readonly loading = signal(false);
  readonly error = signal('');
  readonly saving = signal(false);
  abstract refresh(): void;

  protected load(request: Observable<T>) {
    this.request?.unsubscribe();
    this.loading.set(true);
    this.error.set('');
    this.request = request.pipe(
      takeUntilDestroyed(this.destroyRef),
      finalize(() => this.loading.set(false)),
    ).subscribe({
      next: (value) => this.data.set(value),
      error: (error: unknown) => this.error.set(this.session.handleError(error)),
    });
  }

  empty(message: string) {
    if (this.loading()) return '正在加载…';
    return this.error() ? '加载失败' : message;
  }

  protected save<R>(request: Observable<R>, success: (result: R) => void) {
    if (this.saving()) return;
    this.saving.set(true);
    request.pipe(
      takeUntilDestroyed(this.destroyRef),
      finalize(() => this.saving.set(false)),
    ).subscribe({
      next: success,
      error: (error: unknown) => {
        const message = this.session.handleError(error);
        if (message) this.session.notify(message, true);
      },
    });
  }
}
