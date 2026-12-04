import { Component, EventEmitter, inject, Output, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { finalize } from 'rxjs';
import { apiError, AuthMode, ConsoleApi } from './api';
import { ConsoleSession } from './session';

@Component({
  selector: 'lr-auth',
  standalone: true,
  imports: [FormsModule],
  templateUrl: './auth.component.html',
})
export class AuthComponent {
  readonly session = inject(ConsoleSession);
  private readonly api = inject(ConsoleApi);
  readonly mode = signal<AuthMode>('login');
  readonly saving = signal(false);
  @Output() readonly signedIn = new EventEmitter<void>();
  email = '';
  password = '';
  workspace = '';

  selectMode(mode: AuthMode) {
    this.mode.set(mode);
    this.session.authMessage.set('');
  }

  submit() {
    if (this.saving()) return;
    this.session.authMessage.set('');
    this.saving.set(true);
    this.api.signIn(this.mode(), { email: this.email, password: this.password, workspace_name: this.workspace }).pipe(
      finalize(() => this.saving.set(false)),
    ).subscribe({
      next: (user) => {
        this.signedIn.emit();
        this.session.setUser(user);
      },
      error: (error: unknown) => this.session.authMessage.set(apiError(error)),
    });
  }
}
