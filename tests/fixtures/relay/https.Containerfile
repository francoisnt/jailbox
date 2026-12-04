ARG BASE_IMAGE_DEBIAN
FROM ${BASE_IMAGE_DEBIAN}
RUN apt-get update && apt-get install -y --no-install-recommends git apache2 \
    && rm -rf /var/lib/apt/lists/* \
    && a2enmod ssl cgid env && a2dissite 000-default \
    && install -d -m 0755 /fixture \
    && install -d -m 0700 -o www-data -g www-data /srv/git \
    && runuser -u www-data -- git init --bare --initial-branch=main /srv/git/upstream.git \
    && chmod 0700 /srv/git/upstream.git \
    && runuser -u www-data -- git -C /srv/git/upstream.git config http.receivepack true
COPY https.conf /etc/apache2/sites-available/relay.conf
COPY pre-receive /srv/git/upstream.git/hooks/pre-receive
RUN chmod 0755 /srv/git/upstream.git/hooks/pre-receive \
    && a2ensite relay
EXPOSE 443
CMD ["apache2ctl", "-D", "FOREGROUND"]
