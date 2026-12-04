import { ChangeDetectorRef, Component, DestroyRef, ElementRef, inject, signal, ViewChild } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { FormsModule } from '@angular/forms';
import { finalize, Observable } from 'rxjs';
import { ConsoleSession } from './session';

interface Action {
  title: string;
  description?: string;
  label?: string;
  initial?: string;
  submit: string;
  danger?: boolean;
  run: (name: string) => Observable<unknown>;
}

@Component({
  selector: 'lr-action-dialog',
  standalone: true,
  imports: [FormsModule],
  template: `
    <dialog #dialog id="action-dialog" aria-labelledby="action-title" (cancel)="cancel($event)" (close)="action.set(null)">
      @if (action(); as item) {
        <form id="action-form" class="stack" ngNativeValidate (ngSubmit)="submit(item)">
          <h2 id="action-title">{{ item.title }}</h2>
          @if (item.description) { <p class="muted">{{ item.description }}</p> }
          @if (item.label) {
            <div class="stack">
              <label for="action-name">{{ item.label }}</label>
              <input id="action-name" type="text" name="actionName" required autofocus [(ngModel)]="name" />
            </div>
          }
          @if (error(); as message) { <div class="error-msg" role="alert">{{ message }}</div> }
          <div class="dialog-actions">
            <button class="btn" type="button" [disabled]="saving()" [attr.autofocus]="item.label ? null : ''" (click)="dialog.close()">取消</button>
            <button id="action-submit" class="btn primary" [class.danger]="item.danger" [disabled]="saving()" type="submit">{{ item.submit }}</button>
          </div>
        </form>
      }
    </dialog>
  `,
})
export class ActionDialogComponent {
  @ViewChild('dialog', { static: true }) private dialog!: ElementRef<HTMLDialogElement>;
  private readonly destroyRef = inject(DestroyRef);
  private readonly changeDetector = inject(ChangeDetectorRef);
  private readonly session = inject(ConsoleSession);
  readonly action = signal<Action | null>(null);
  readonly error = signal('');
  readonly saving = signal(false);
  name = '';

  open(action: Action) {
    this.name = action.initial ?? '';
    this.error.set('');
    this.action.set(action);
    this.changeDetector.detectChanges();
    this.dialog.nativeElement.showModal();
  }

  cancel(event: Event) {
    if (this.saving()) event.preventDefault();
  }

  submit(action: Action) {
    if (this.saving()) return;
    const name = this.name.trim();
    if (action.label && !name) {
      this.error.set('请输入名称。');
      return;
    }
    this.error.set('');
    this.saving.set(true);
    action.run(name).pipe(
      takeUntilDestroyed(this.destroyRef),
      finalize(() => this.saving.set(false)),
    ).subscribe({
      next: () => this.dialog.nativeElement.close(),
      error: (error: unknown) => this.error.set(this.session.handleError(error)),
    });
  }
}
