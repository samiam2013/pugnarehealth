# Pugnare Health 

Pugnare - verb (Latin) to fight, struggle with

https://pugnarehealth.org

Project to help people get the available savings on medical supplies and 
medicine needed for diseases on the metabolic health spectrum like diabetes, 
oesity, ASCVD (athero-sclerotic cardio-vascular disease), etc.

It's structured as a bunch of JSON data and a github action that re-deploys
the page daily after checking the FDA labels don't have updates (marking them as
outdated on the  page if they do) via API. The hope is that with good enough 
validation anyone can request a change and as long as it passes CI I could basically
approve it in without worry.

## FDA label freshness checks

Each daily build looks up every medication's application number (taken from its
`fda_label_file` URL) in openFDA's [Drugs@FDA API](https://open.fda.gov/apis/drug/drugsfda/),
which lists every approved label PDF FDA has posted for that application. If FDA
posted a label after the one the catalog links to, the medication is marked as
outdated on the page, the build log prints the new PDF link, and the workflow
automatically opens or updates a GitHub tracking issue (closing it automatically
once all labels are current). To update a label, open that link, check it, then
set `fda_label_file` to it and `fda_label_file_updated` to today's date. Devices
without an FDA drug label set `"skip_fda_label": true` instead.

May your health be improved and your savings many! 🤞
