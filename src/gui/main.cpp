// main.cpp — GUI 入口
#include <QApplication>
#include "MainWindow.h"

int main(int argc, char** argv){
    QApplication app(argc, argv);
    app.setApplicationName("LanChat");
    app.setOrganizationName("LanChat");
    app.setApplicationDisplayName("局域网通信");

    MainWindow w;
    w.resize(900, 560);
    w.show();
    return app.exec();
}