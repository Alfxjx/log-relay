import { Component, OnInit, signal } from '@angular/core';
import { tap } from 'rxjs';
import { ActionDialogComponent } from '../action-dialog.component';
import { ClientToken } from '../api';
import { Page } from '../page';
import { LocalTimePipe, PageErrorComponent } from '../shared';

@Component({
  selector: 'lr-tokens',
  standalone: true,
  imports: [ActionDialogComponent, LocalTimePipe, PageErrorComponent],
  templateUrl: './tokens.component.html',
})
export class TokensComponent extends Page<ClientToken[]> implements OnInit {
  readonly setup = signal('');

  ngOnInit() { this.refresh(); }
  override refresh() { this.load(this.api.tokens()); }

  issue(dialog: ActionDialogComponent) {
    dialog.open({
      title: '签发客户端令牌', label: '令牌名称', initial: 'cli-token', submit: '签发令牌',
      run: (name) => this.api.createToken(name).pipe(tap(({ token }) => {
        const url = this.session.config()?.public_url;
        this.setup.set(`Token: ${token}\n\n# 使用示例\nlogrelay-fetch --server ${url} --token ${token} --param since=24h`);
        this.refresh();
      })),
    });
  }

  revoke(dialog: ActionDialogComponent, id: string) {
    dialog.open({
      title: '吊销客户端令牌', description: '使用此令牌的客户端将失去访问权限。', submit: '吊销令牌', danger: true,
      run: () => this.api.revokeToken(id).pipe(tap(() => {
        this.session.notify('已吊销令牌');
        this.refresh();
      })),
    });
  }
}
