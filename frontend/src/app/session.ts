import { computed, inject, Injectable, signal } from '@angular/core';
import { catchError, map, of, switchMap, throwError } from 'rxjs';
import { apiError, ConsoleApi, PublicConfig, unauthorized, User } from './api';

@Injectable({ providedIn: 'root' })
export class ConsoleSession {
  private readonly api = inject(ConsoleApi);
  readonly config = signal<PublicConfig | null>(null);
  readonly user = signal<User | null>(null);
  readonly startup = signal<'loading' | 'ready' | 'error'>('loading');
  readonly authMessage = signal('');
  readonly notification = signal<{ message: string; error: boolean } | null>(null);
  readonly mode = computed(() => this.config()?.billing_enabled ? 'SaaS 模式' : '自托管模式');
  private noticeTimer?: ReturnType<typeof setTimeout>;

  boot() {
    this.startup.set('loading');
    this.api.config().pipe(
      switchMap((config) => this.api.session().pipe(
        catchError((error: unknown) => unauthorized(error) ? of(null) : throwError(() => error)),
        map((user) => ({ config, user })),
      )),
    ).subscribe({
      next: ({ config, user }) => {
        this.config.set(config);
        this.user.set(user);
        this.startup.set('ready');
      },
      error: () => this.startup.set('error'),
    });
  }

  setUser(user: User | null, message = '') {
    clearTimeout(this.noticeTimer);
    this.notification.set(null);
    this.authMessage.set(message);
    this.user.set(user);
  }

  notify(message: string, error = false) {
    clearTimeout(this.noticeTimer);
    this.notification.set({ message, error });
    this.noticeTimer = setTimeout(() => this.notification.set(null), 4000);
  }

  handleError(error: unknown): string {
    if (unauthorized(error)) {
      this.setUser(null, '登录已过期，请重新登录。');
      return '';
    }
    return apiError(error);
  }
}
