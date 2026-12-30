// ChatView.cpp — QQ 风格聊天气泡实现
#include "ChatView.h"
#include <QScrollArea>
#include <QScrollBar>
#include <QVBoxLayout>
#include <QHBoxLayout>
#include <QLabel>
#include <QLineEdit>
#include <QPushButton>
#include <QStyle>
#include <QEvent>

ChatView::ChatView(QWidget* parent) : QWidget(parent){
    scroll_ = new QScrollArea(this);
    scroll_->setWidgetResizable(true);
    scroll_->setFrameStyle(QFrame::NoFrame);
    inner_ = new QWidget;
    layout_ = new QVBoxLayout(inner_);
    layout_->setContentsMargins(8,8,8,8);
    layout_->addSpacing(4);
    scroll_->setWidget(inner_);

    // 底部输入栏
    input_ = new QLineEdit(this);
    input_->setPlaceholderText("输入消息，回车发送…");
    input_->setClearButtonEnabled(true);
    sendBtn_ = new QPushButton("发送", this);
    fileBtn_ = new QPushButton("📁 发文件", this);
    auto* bottom = new QHBoxLayout;
    bottom->addWidget(input_);
    bottom->addWidget(fileBtn_);
    bottom->addWidget(sendBtn_);

    auto* outer = new QVBoxLayout(this);
    outer->setContentsMargins(0,0,0,0);
    outer->addWidget(scroll_, 1);
    outer->addLayout(bottom);

    connect(sendBtn_, &QPushButton::clicked, this, &ChatView::onSend);
    connect(input_, &QLineEdit::returnPressed, this, &ChatView::onSend);
    connect(fileBtn_, &QPushButton::clicked, this, &ChatView::fileSendRequested);
}

void ChatView::setPeerTitle(const QString& title){
    peerTitle_ = title;
    // 标题显示在系统消息区顶部（简单处理：追加一条系统提示）
    addSystem("— 与 " + title + " 的对话 —");
}

void ChatView::addBubble(const QString& html, bool incoming){
    auto* bubble = new QLabel;
    bubble->setText(html);
    bubble->setTextFormat(Qt::RichText);
    bubble->setWordWrap(true);
    bubble->setMaximumWidth(420);
    bubble->setMargin(0);
    // 样式：Incoming 灰底，Outgoing 绿底（QQ 配色）
    QString bg = incoming ? "#ececec" : "#c7e6a8";
    bubble->setStyleSheet(
        QString("background-color:%1; border-radius:8px; padding:8px 12px; color:#222;").arg(bg));
    auto* row = new QWidget;
    auto* hl = new QHBoxLayout(row);
    hl->setContentsMargins(0,0,0,0);
    if(incoming){ hl->addStretch(1); hl->addWidget(bubble); }
    else        { hl->addWidget(bubble); hl->addStretch(1); }
    layout_->addWidget(row);
    // 滚到底部
    // QScrollArea 会在内容增长时自动调整；手动滚动到底
    scroll_->verticalScrollBar()->setValue(scroll_->verticalScrollBar()->maximum());
}

void ChatView::appendIncoming(const QString& peerName, const QString& text){
    QString html = "<b>" + peerName.toHtmlEscaped() + "</b><br>" + text.toHtmlEscaped().replace("\n","<br>");
    addBubble(html, true);
}

void ChatView::appendOutgoing(const QString& text){
    QString html = text.toHtmlEscaped().replace("\n","<br>");
    addBubble(html, false);
}

void ChatView::addSystem(const QString& text){
    auto* lbl = new QLabel(text);
    lbl->setAlignment(Qt::AlignCenter);
    lbl->setStyleSheet("color:#888; font-size:12px;");
    layout_->addWidget(lbl);
    scroll_->verticalScrollBar()->setValue(scroll_->verticalScrollBar()->maximum());
}

void ChatView::appendSystem(const QString& text){ addSystem(text); }

void ChatView::appendFileEvent(const QString& text){
    auto* lbl = new QLabel(text);
    lbl->setAlignment(Qt::AlignCenter);
    lbl->setStyleSheet("color:#0a7; font-size:12px;");
    layout_->addWidget(lbl);
    scroll_->verticalScrollBar()->setValue(scroll_->verticalScrollBar()->maximum());
}

void ChatView::onSend(){
    QString t = input_->text().trimmed();
    if(t.isEmpty()) return;
    emit textSendRequested(t);
    input_->clear();
    input_->setFocus();
}

#include "ChatView.moc"