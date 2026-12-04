import { Component, ElementRef, inject, OnInit, signal, ViewChild } from '@angular/core';
import { finalize } from 'rxjs';
import { ConsoleApi } from './api';
import { AuthComponent } from './auth.component';
import { AdminComponent } from './pages/admin.component';
import { AgentsComponent } from './pages/agents.component';
import { OverviewComponent, ConsolePage } from './pages/overview.component';
import { TasksComponent } from './pages/tasks.component';
import { TokensComponent } from './pages/tokens.component';
import { ConsoleSession } from './session';

@Component({
  selector: 'lr-console',
  standalone: true,
  imports: [AuthComponent, OverviewComponent, AgentsComponent, TokensComponent, TasksComponent, AdminComponent],
  templateUrl: './app.component.html',
})
export class AppComponent implements OnInit {
  readonly session = inject(ConsoleSession);
  private readonly api = inject(ConsoleApi);
  readonly page = signal<ConsolePage>('overview');
  readonly signingOut = signal(false);
  readonly navigation = [
    { id: 'overview', label: '总览', icon: 'grid' },
    { id: 'agents', label: '设备', icon: 'device' },
    { id: 'tokens', label: '客户端令牌', icon: 'token' },
    { id: 'tasks', label: '任务与文件', icon: 'tasks' },
    { id: 'admin', label: '管理后台', icon: 'admin' },
  ] as const;
  @ViewChild('workspace') workspace?: ElementRef<HTMLElement>;

  ngOnInit() { this.session.boot(); }

  navigate(page: ConsolePage, focus = false) {
    this.page.set(page);
    if (focus) {
      requestAnimationFrame(() => {
        const heading = this.workspace?.nativeElement.querySelector('h1');
        heading?.focus({ preventScroll: true });
        window.scrollTo(0, 0);
      });
    }
  }

  signOut() {
    if (this.signingOut()) return;
    this.signingOut.set(true);
    this.api.signOut().pipe(finalize(() => this.signingOut.set(false))).subscribe({
      next: () => this.session.setUser(null),
      error: (error: unknown) => {
        const message = this.session.handleError(error);
        if (message) this.session.notify(message, true);
      },
    });
  }
}
